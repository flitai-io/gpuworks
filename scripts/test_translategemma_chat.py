"""Exercise the published pre-start script and the resulting Jinja offline."""

import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

import yaml
from jinja2 import StrictUndefined
from jinja2.sandbox import ImmutableSandboxedEnvironment


GOOGLE_MODELS = (Path(__file__).resolve().parents[1] / "internal/server/inferencecatalog/seed"
         / "catalog/models/google")
LANGUAGES = '{%- set languages = {"en":"English","zh":"Chinese","fr":"French","de":"German",} -%}'
# The source templates differ after their language tables. Only the table
# belongs to the checkpoint when serving the optimized profile.
# Exercise the native lookup on the first user content part with the fields
# that the OpenAI parser actually forwards to the checkpoint.
GOOGLE = LANGUAGES + """{%- set part = messages[0].content[0] -%}
{{ languages[part.source_lang_code] }}>{{ languages[part.target_lang_code] }}:{{ part.text }}"""
INFOMANIAK = LANGUAGES + """{% set text = messages[0].content %}
{% if '<<<custom>>>' in text %}{{ text.split('<<<custom>>>') | last }}{% endif %}"""


def raise_template_error(message):
    raise ValueError(message)


def generate_template(spec, source, original, model):
    if source == "huggingface":
        (model / "chat_template.jinja").write_text(original, encoding="utf-8")
    else:
        metadata = json.dumps({"chat_template": original})
        (model / "tokenizer_config.json").write_text(metadata, encoding="utf-8")
    generated = model / "chat.jinja"
    path = spec["args"][spec["args"].index("--chat-template") + 1]
    script = spec["pre_start_script"].replace(path, str(generated))
    subprocess.run(["sh", "-eu"], input=script, text=True, check=True,
                   env=dict(os.environ, TRANSLATEGEMMA_MODEL_PATH=str(model)), timeout=10)
    return generated.read_text(encoding="utf-8")


class TranslateGemmaChatTest(unittest.TestCase):
    def test_google_profiles_render_standard_user_text(self):
        env = ImmutableSandboxedEnvironment(undefined=StrictUndefined)
        text = "Hello! Please reply with one short sentence."
        profiles = {
            "4b": ["bf16-small-4b-vllm-nvidia-general", "bf16-vllm-ppu-10042cb0"],
            "27b": ["bf16-default-vllm-nvidia-general", "bf16-vllm-ppu-7d10f0b7"],
        }
        for size, names in profiles.items():
            catalog = GOOGLE_MODELS / f"translategemma-{size}-it" / "model.yaml"
            specs = {spec["name"]: spec for spec in yaml.safe_load(catalog.read_text(encoding="utf-8"))["specs"]}
            for name in names:
                with self.subTest(profile=name), tempfile.TemporaryDirectory() as tmp:
                    spec = specs[name]
                    template = env.from_string(generate_template(spec, "huggingface", GOOGLE, Path(tmp)))
                    for content in (text, [{"type": "text", "text": text}]):
                        messages = [{"role": "user", "content": content}]
                        self.assertEqual(template.render(messages=messages), f"English>Chinese:{text}")
                        self.assertEqual(template.render(messages=messages, target_lang_code="de"),
                                         f"English>German:{text}")

    def test_optimized_profile_has_one_request_contract(self):
        catalog = GOOGLE_MODELS / "translategemma-27b-it" / "model.yaml"
        specs = yaml.safe_load(catalog.read_text(encoding="utf-8"))["specs"]
        spec = next(spec for spec in specs if spec["name"] == "bf16-vllm-optimized-vllm-nvidia-general")
        env = ImmutableSandboxedEnvironment(undefined=StrictUndefined)
        env.globals["raise_exception"] = raise_template_error
        marker = "<<<source>>>fr<<<target>>>de<<<text>>>Bonjour"
        # Both pinned upstream templates render these exact bytes for a fr/de request.
        native_prompt = (
            "<bos><start_of_turn>user\nYou are a professional French (fr) to German (de) translator. "
            "Your goal is to accurately convey the meaning and nuances of the original French text "
            "while adhering to German grammar, vocabulary, and cultural sensitivities.\n"
            "Produce only the German translation, without any additional explanations or commentary. "
            "Please translate the following French text into German:\n\n\n"
            "Bonjour<end_of_turn>\n<start_of_turn>model\n"
        ).encode("utf-8")
        for source, original in (("huggingface", INFOMANIAK), ("modelscope", GOOGLE)):
            with self.subTest(source=source), tempfile.TemporaryDirectory() as tmp:
                template = env.from_string(generate_template(spec, source, original, Path(tmp)))

                def render(content, **kwargs):
                    parts = [{"type": "text", "text": content}] if isinstance(content, str) else content
                    return template.render(messages=[{"role": "user", "content": parts}],
                                           bos_token="<bos>", add_generation_prompt=True, **kwargs)

                for value in (marker, "\n  " + marker):
                    self.assertEqual(render(value).encode("utf-8"), native_prompt)
                for value in ("The syntax <<<custom>>> is documented.",
                              "  The syntax <<<custom>>> is documented.\n",
                              "<<<source>>>fr<<<target>>>de",
                              "Example: " + marker):
                    prompt = render(value)
                    self.assertIn("English (en) to Chinese (zh)", prompt)
                    self.assertTrue(prompt.endswith(value + "<end_of_turn>\n<start_of_turn>model\n"))
                value = "Bonjour <<<custom>>> littéral"
                prompt = render(marker.replace("Bonjour", value))
                self.assertTrue(prompt.endswith(value + "<end_of_turn>\n<start_of_turn>model\n"))
                self.assertEqual(render("\n <<<custom>>>Keep <<<custom>>> literally"),
                                 "<bos><start_of_turn>user\nKeep <<<custom>>> literally"
                                 "<end_of_turn>\n<start_of_turn>model\n")
                self.assertIn("French (fr) to German (de)",
                              render("Bonjour", source_lang_code="fr", target_lang_code="de"))
                with self.assertRaisesRegex(ValueError, "one text part"):
                    render([{"type": "image"}])


if __name__ == "__main__":
    unittest.main()
