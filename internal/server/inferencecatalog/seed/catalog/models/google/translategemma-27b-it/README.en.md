# TranslateGemma 27B

The OpenAI chat endpoint translates English text to Chinese by default. Send a
plain string or one text content part in each user turn. To choose a different
language pair, send supported language codes in the request's
`chat_template_kwargs`, for example
`{"source_lang_code":"en","target_lang_code":"de"}`.

The Google profiles also accept one image part per turn for text extraction
and translation.
The optimized profile accepts text with either download source. It also accepts
leading `<<<source>>>…<<<target>>>…<<<text>>>…` and `<<<custom>>>…` prompts.
