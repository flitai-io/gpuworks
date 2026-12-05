"""Fixed-source AST contract tests; no sandbox, GPU or external process is started."""
import ast
import os
from pathlib import Path
import sys
from types import SimpleNamespace
from typing import Any, Optional
import unittest
from unittest.mock import patch

ROOT = Path(sys.argv.pop(1))


def load(name, ns):
    tree = ast.parse((ROOT / 'tools/terminal_tool.py').read_text())
    node = next(n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == name)
    exec(compile(ast.Module(body=[node], type_ignores=[]), name, 'exec'), ns)
    return ns[name]


class Rejected(Exception):
    pass


class ForegroundTests(unittest.TestCase):
    def plan(self, timeout=None, background=False, command='echo safe', default=60):
        ns = dict(Any=Any, Optional=Optional, _ExecPlan=SimpleNamespace, os=os,
                  _Rejected=Rejected, _error_json=lambda text, **kw: text,
                  tool_error=lambda text: text, FOREGROUND_MAX_TIMEOUT=600,
                  _get_env_config=lambda: dict(env_type='local', cwd='/workspace', timeout=default),
                  _resolve_container_task_id=lambda task: 'task', resolve_task_overrides=lambda task: {},
                  _select_image=lambda *args: '', coerce_ssh_remote_cwd=lambda cwd, kind: cwd,
                  get_session_cwd=lambda task: '', _resolve_task_host_cwd=lambda *args: '',
                  _is_container_backend=lambda kind: False,
                  trailing_amp_background_command=lambda cmd: cmd[:-1] if cmd.endswith('&') else None,
                  _foreground_background_guidance=lambda cmd: None)
        return load('_plan_execution', ns)(command, task_id='task', timeout=timeout,
                                           background=background, _host_local=True)

    def test_default_promotion_and_yield_unchanged(self):
        with patch.dict(os.environ, HERMES_FOREGROUND_ONLY='0'):
            self.assertEqual(self.plan(900).promoted_from_foreground_timeout, 900)
            self.assertEqual(self.plan(command='echo safe&').auto_background_command, 'echo safe')
            fn = load('_yield_kwargs', dict(os=os, yield_to_background_handler=lambda **kw: 'handler'))
            self.assertEqual(fn('echo'), {'yield_handler': 'handler'})

    def test_opt_in_bounded_no_promotion_or_yield(self):
        with patch.dict(os.environ, HERMES_FOREGROUND_ONLY='1'):
            plan = self.plan(900)
            self.assertEqual(plan.effective_timeout, 600)
            self.assertIsNone(plan.promoted_from_foreground_timeout)
            self.assertEqual(self.plan(default=1000).effective_timeout, 600)
            for kwargs in (dict(background=True), dict(command='echo safe&'),
                           dict(timeout=float('inf')), dict(timeout=float('nan')), dict(timeout=True)):
                with self.assertRaises(Rejected):
                    self.plan(**kwargs)
            fn = load('_yield_kwargs', dict(os=os, yield_to_background_handler=lambda **kw: self.fail('must not yield')))
            self.assertEqual(fn('echo'), {})

    def test_owned_group_cleanup_on_return_and_error(self):
        tree = ast.parse((ROOT / 'tools/environments/local.py').read_text())
        cls = next(n for n in tree.body if isinstance(n, ast.ClassDef) and n.name == 'LocalEnvironment')
        fn = next(n for n in cls.body if isinstance(n, ast.FunctionDef) and n.name == '_wait_for_process')
        test_cls = ast.ClassDef(name='Subject', bases=[ast.Name(id='Base', ctx=ast.Load())], keywords=[], body=[fn], decorator_list=[])
        actions = []
        class Base:
            def _wait_for_process(self, proc, *args, **kwargs):
                if kwargs.get('error'):
                    raise RuntimeError('fixture failure')
                return {'exit_code': 0}
        ns = dict(Base=Base, os=os, release_process_groups=lambda groups: actions.append(('release', groups)))
        exec(compile(ast.fix_missing_locations(ast.Module(body=[test_cls], type_ignores=[])), 'local.py', 'exec'), ns)
        subject = ns['Subject']()
        subject._kill_process = lambda proc: actions.append(('kill-owned', proc._hermes_owned_pgid))
        for mode, error, expected in [('0', False, ['release']), ('1', False, ['kill-owned', 'release']), ('1', True, ['kill-owned', 'release'])]:
            actions.clear()
            with patch.dict(os.environ, HERMES_FOREGROUND_ONLY=mode):
                proc = SimpleNamespace(_hermes_owned_pgid=123)
                if error:
                    with self.assertRaises(RuntimeError):
                        subject._wait_for_process(proc, error=True)
                else:
                    subject._wait_for_process(proc)
                self.assertEqual([a[0] for a in actions], expected)
                self.assertIsNone(proc._hermes_owned_pgid)
        actions.clear()
        with patch.dict(os.environ, HERMES_FOREGROUND_ONLY='1'):
            subject._wait_for_process(SimpleNamespace())
        self.assertEqual(actions, [])

    def test_entry_rejects_managed_flags_before_environment_acquisition(self):
        tree = ast.parse((ROOT / 'tools/terminal_tool.py').read_text())
        fn = next(n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == 'terminal_tool')
        guards = [n for n in ast.walk(fn) if isinstance(n, ast.If) and 'HERMES_FOREGROUND_ONLY' in ast.unparse(n.test)]
        self.assertEqual(len(guards), 1)
        text = ast.unparse(guards[0].test)
        self.assertTrue(all(flag in text for flag in ('background', 'pty', 'persist_on_release')))
        acquire = next(n for n in ast.walk(fn) if isinstance(n, ast.Call) and isinstance(n.func, ast.Name) and n.func.id == '_acquire_env')
        self.assertTrue(guards[0].lineno < acquire.lineno)


if __name__ == '__main__':
    unittest.main(verbosity=2)
