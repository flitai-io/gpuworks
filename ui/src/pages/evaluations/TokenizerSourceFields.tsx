import { Button } from "../../components/ui/button";
import { Input } from "../../components/ui/input";
import { RadioGroup, RadioGroupItem } from "../../components/ui/radio-group";
import { FormField } from "../../ui-kit/form/FormField";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { useRef } from "react";
import { z } from "zod";
import { useTranslation } from "react-i18next";
import type { TokenizerSource } from "./tokenizerSource";
import { tokenizerReferenceName } from "./tokenizerSource";

const tokenizerExtensions = [".json", ".model", ".tiktoken"];

export default function TokenizerSourceFields({ source, dataset, targetKind, tokenizerRef, onUpload }: {
	source: TokenizerSource;
	dataset: string;
	targetKind: "instance" | "external";
	tokenizerRef?: string;
	onUpload: (file: File) => void;
}) {
	const fileInput = useRef<HTMLInputElement>(null);
	const { t } = useTranslation("evaluations");
	const tokenLengthControlled = dataset === "agentic" || dataset === "random";
	const currentFile = tokenizerReferenceName(tokenizerRef);
	// The automatic source asks the target's tokenize endpoint first; an
	// external endpoint has no machine or repository behind it, so there it is
	// that endpoint alone. Token-length workloads cannot estimate, so estimation
	// is offered only where it can actually be used.
	const automatic = source === "auto";
	const helpKey = automatic ? (targetKind === "instance" ? "wizard.tokenizerAutoHelp" : "wizard.tokenizerAutoExternalHelp") : source === "engine" ? "wizard.tokenizerEngineHelp" : tokenLengthControlled ? "wizard.tokenizerControlledHelp" : targetKind === "instance" ? "wizard.tokenizerManagedHelp" : "wizard.tokenizerHelp";
	const repository = source === "huggingface" || source === "modelscope";

	return <>
		<FormField name="tokenizer_source" label={t("wizard.tokenizerSource")} description={t(helpKey)}>
			{field => <RadioGroup id={field.id} aria-label={t("wizard.tokenizerSource")} value={field.value} onValueChange={field.onChange} className="flex flex-wrap gap-3">
				{[
				{ value: "auto", label: t("wizard.tokenizerAuto") },
				{ value: "engine", label: t("wizard.tokenizerEngine") },
				{ value: "estimate", label: t("wizard.tokenizerEstimate"), disabled: tokenLengthControlled },
				{ value: "huggingface", label: "Hugging Face" },
				{ value: "modelscope", label: "ModelScope" },
				{ value: "upload", label: t("wizard.uploadFile") },
			].map(item => <label key={item.value} className="flex items-center gap-2">
					<RadioGroupItem aria-label={item.label} value={item.value} disabled={item.disabled} />{item.label}
				</label>)}
			</RadioGroup>}
		</FormField>
		{source === "upload" ? <FormField name="tokenizer_ref" label={null} rules={{ validate: value => z.string().trim().min(1).safeParse(value).success || t("wizard.tokenizerRequired") }}>
			{field => <div className="flex flex-col items-start gap-2">
				{currentFile && <span className="text-fg-muted">{t("wizard.currentTokenizerFile", { name: currentFile })}</span>}
				<input hidden type="file" ref={fileInput} accept={tokenizerExtensions.join(",")} onChange={event => {
					const file = event.target.files?.[0];
					if (file) onUpload(file);
					event.target.value = "";
				}} />
				<Button type="button" id={field.id} ref={field.ref} variant="secondary" leadingIcon={ConsoleIcon.upload}
					onDragOver={event => event.preventDefault()}
					onDrop={event => {
						event.preventDefault();
						const file = Array.from(event.dataTransfer.files).find(item => tokenizerExtensions.some(ext => item.name.toLowerCase().endsWith(ext)));
						if (file) onUpload(file);
					}}
					onClick={() => fileInput.current?.click()}>{t("wizard.uploadTokenizer")}</Button>
			</div>}
		</FormField> : repository ? <FormField name="tokenizer_repo" required label={t("wizard.modelRepository")} rules={{ validate: value => z.string().trim().min(1).safeParse(value).success || t("wizard.tokenizerRepositoryRequired") }}>
			{field => <Input {...field} value={field.value ?? ""} placeholder={t("wizard.modelRepositoryPlaceholder")} />}
		</FormField> : null}
	</>;
}
