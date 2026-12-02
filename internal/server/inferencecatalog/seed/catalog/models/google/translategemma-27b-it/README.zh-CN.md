# TranslateGemma 27B

OpenAI chat 端点默认将英文翻译成中文。每个用户轮次可发送一个字符串或一个文本内容项。
要选择其他语言对，请在请求的 `chat_template_kwargs` 中提供模型支持的语言代码，
例如 `{"source_lang_code":"en","target_lang_code":"de"}`。

Google 档位也接受每轮一个图片内容项，用于提取并翻译图片中的文字。
优化档位使用任一下载来源时都接受文本，也支持位于正文开头的
`<<<source>>>…<<<target>>>…<<<text>>>…` 和 `<<<custom>>>…` 格式。
