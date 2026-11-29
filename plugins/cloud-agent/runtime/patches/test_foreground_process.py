"""Real LocalEnvironment process tests; run only inside an isolated task cgroup.

Args: fixed upstream source tree, independently patched local.py, task directory.
No source or installed environment is modified. Only recorded test PID identities
are signalled, and cgroup teardown bounds any unexpected leaked test child.
"""
import importlib.util
import os
from pathlib import Path
import signal
import sys
import time
import unittest

SOURCE, PATCHED, WORK = map(Path, sys.argv[1:4])
del sys.argv[1:4]
sys.dont_write_bytecode = True
sys.path.insert(0, str(SOURCE))
os.environ['HERMES_HOME'] = str(WORK / 'home')
os.environ['TERMINAL_TEMP_DIR'] = str(WORK)
WORK.mkdir(parents=True, exist_ok=True)
(WORK / 'home').mkdir(exist_ok=True)
spec = importlib.util.spec_from_file_location('tools.environments.local', PATCHED)
module = importlib.util.module_from_spec(spec)
sys.modules[spec.name] = module
spec.loader.exec_module(module)


def identity(pid):
    try:
        fields = Path(f'/proc/{pid}/stat').read_text().rsplit(')', 1)[1].split()
        return fields[0], fields[19]
    except FileNotFoundError:
        return None


class RecordingEnvironment(module.LocalEnvironment):
    def __init__(self, *args, **kwargs):
        self.cleanup_observations = []
        super().__init__(*args, **kwargs)

    def _kill_process(self, proc):
        leader_state = proc.poll()
        same_group = False
        path = WORK / 'success.pid'
        if path.exists():
            pid = int(path.read_text())
            try:
                same_group = os.getpgid(pid) == getattr(proc, '_hermes_pgid', None)
            except ProcessLookupError:
                pass
        self.cleanup_observations.append((leader_state, same_group))
        return super()._kill_process(proc)


class ProcessTests(unittest.TestCase):
    def setUp(self):
        self.children = []
        os.environ['HERMES_FOREGROUND_ONLY'] = '0'
        self.env = RecordingEnvironment(cwd=str(WORK), timeout=5, persistent=False)
        self.env.cleanup_observations = []
        for name in ('success.pid', 'timeout.pid', 'default.pid'):
            (WORK / name).unlink(missing_ok=True)

    def tearDown(self):
        for pid, start in self.children:
            current = identity(pid)
            if current and current[1] == start and current[0] != 'Z':
                os.kill(pid, signal.SIGKILL)
        self.env.cleanup()

    def child(self, filename):
        pid = int((WORK / filename).read_text())
        state = identity(pid)
        if state:
            self.children.append((pid, state[1]))
        return pid

    def assert_stopped(self, pid):
        for _ in range(50):
            state = identity(pid)
            if state is None or state[0] == 'Z':
                return
            time.sleep(.02)
        self.fail(f'recorded test child {pid} still running')

    def execute(self, command, timeout=3):
        return self.env.execute(command, timeout=timeout, bounded_capture=True,
                                rewrite_compound_background=False)

    def test_short_success(self):
        os.environ['HERMES_FOREGROUND_ONLY'] = '1'
        result = self.execute("printf foreground-success")
        self.assertEqual(result['returncode'], 0)
        self.assertIn('foreground-success', result['output'])

    def test_timeout_stops_same_group_child(self):
        os.environ['HERMES_FOREGROUND_ONLY'] = '1'
        result = self.execute('sleep 30 >/dev/null 2>&1 & echo $! > timeout.pid; wait', timeout=1)
        pid = self.child('timeout.pid')
        self.assertEqual(result['returncode'], 124)
        self.assert_stopped(pid)

    def test_exited_leader_still_cleans_same_group_child(self):
        os.environ['HERMES_FOREGROUND_ONLY'] = '1'
        result = self.execute('sleep 30 >/dev/null 2>&1 & echo $! > success.pid; printf done')
        pid = self.child('success.pid')
        self.assertEqual(self.env.cleanup_observations, [(0, True)])
        self.assertEqual(result['returncode'], 0)
        self.assert_stopped(pid)

    def test_default_keeps_child_until_exact_identity_cleanup(self):
        os.environ['HERMES_FOREGROUND_ONLY'] = '0'
        result = self.execute('sleep 30 >/dev/null 2>&1 & echo $! > default.pid; printf done')
        pid = self.child('default.pid')
        self.assertEqual(result['returncode'], 0)
        self.assertTrue(identity(pid) is not None and identity(pid)[0] != 'Z')


if __name__ == '__main__':
    unittest.main(verbosity=2)
