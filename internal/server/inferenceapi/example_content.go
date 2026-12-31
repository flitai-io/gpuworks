package inferenceapi

import (
	"fmt"
	"strings"
)

// normalizeExampleContent checks a declared example_content and replaces it
// with a copy of its own. It is the whole content of the example's user
// message, so only a chat operation takes it, and neither of the other two
// declarations of that content may stand beside it. Each part is a text part
// with a text to send, kept as written, and names both language codes or
// neither: a translation template that reads one reads the other. An empty
// list declares nothing.
func normalizeExampleContent(operation *Operation, definition Definition) error {
	if len(operation.ExampleContent) == 0 {
		operation.ExampleContent = nil
		return nil
	}
	if definition.Type != OperationChat {
		return fmt.Errorf("example_content is only valid for %s", OperationChat)
	}
	if _, declared := operation.ExampleInput[ChatExampleInput]; declared {
		return fmt.Errorf("example_content and example_input.%s both state the example message; declare one", ChatExampleInput)
	}
	if operation.RequiresInlineImage {
		return fmt.Errorf("example_content and requires_inline_image both state the example message; declare one")
	}
	parts := append([]ExampleContentPart(nil), operation.ExampleContent...)
	for index := range parts {
		part := &parts[index]
		if part.Type != "text" {
			return fmt.Errorf("example_content[%d].type must be text", index)
		}
		if strings.TrimSpace(part.Text) == "" {
			return fmt.Errorf("example_content[%d].text must not be empty", index)
		}
		part.SourceLangCode = strings.TrimSpace(part.SourceLangCode)
		part.TargetLangCode = strings.TrimSpace(part.TargetLangCode)
		if (part.SourceLangCode == "") != (part.TargetLangCode == "") {
			return fmt.Errorf("example_content[%d] must name both source_lang_code and target_lang_code, or neither", index)
		}
	}
	operation.ExampleContent = parts
	return nil
}
