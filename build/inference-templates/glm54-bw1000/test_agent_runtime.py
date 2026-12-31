import tempfile
from pathlib import Path
from types import SimpleNamespace
import unittest
from unittest.mock import MagicMock

import apply_patch
from test_patch import _seed_fake_sglang


class AgentRuntimeTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        root = Path(temp.name)
        _seed_fake_sglang(root)
        self.srt = root / "srt"
        self.chat = self.srt / "entrypoints/openai/serving_chat.py"
        self.worker = self.srt / "speculative/dflash_worker_v2.py"
        apply_patch.patch_agent_runtime(self.srt)

    def test_only_one_owner_of_reasoning(self):
        parser = MagicMock()
        env = {"FunctionCallParser": lambda *_: parser}
        exec(self.chat.read_text(encoding="utf-8"), env)
        handler = env["Handler"]()
        handler.tool_call_parser = "glm47"
        for mode in (True, False):
            for choice in ("required", "auto"):
                request = SimpleNamespace(
                    tools=[], tool_choice=choice, parallel_tool_calls=False,
                    chat_template_kwargs={"enable_thinking": True},
                )
                handler.constraint(request, mode)
                parser.get_structure_constraint.assert_called_with(
                    choice, parallel_tool_calls=False, thinking_mode=mode,
                )

    def test_agree_on_the_draft_before_grammar_mask(self):
        events = []
        group = MagicMock()
        group.broadcast.side_effect = lambda ids, src: events.append(("share", ids, src))
        tree = MagicMock()
        tree.from_linear_chain.side_effect = lambda ids: events.append(("mask", ids))
        env = {"get_dp_tp_group": lambda: group, "GrammarTree": tree}
        exec(self.worker.read_text(encoding="utf-8"), env)
        draft = MagicMock()
        draft.__getitem__.return_value.copy_.side_effect = lambda _: events.append("copy")
        for constrained in (False, True):
            events.clear()
            env["Worker"]().verify(SimpleNamespace(has_grammar=constrained), draft, None)
            expected = ["copy"]
            if constrained:
                expected.extend([("share", draft, 0), ("mask", draft)])
            self.assertEqual(events, expected)

    def test_unknown_or_ambiguous_source_is_rejected(self):
        for path in (self.chat, self.worker):
            original = path.read_text(encoding="utf-8")
            for broken in ("pass\n", original * 2):
                path.write_text(broken, encoding="utf-8")
                with self.assertRaisesRegex(RuntimeError, "Unexpected GLM-5.4"):
                    apply_patch.patch_agent_runtime(self.srt)
                self.assertEqual(path.read_text(encoding="utf-8"), broken)
            path.write_text(original, encoding="utf-8")


if __name__ == "__main__":
    unittest.main()
