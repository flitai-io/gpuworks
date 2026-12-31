import { forwardRef, useState, type ComponentProps } from "react";
import { useTranslation } from "react-i18next";
import type { SSHKey } from "../../computeContainerApi";
import { Button } from "../../components/ui/button";
import { MultiSelect } from "../../ui-kit/MultiSelect";
import AddKeyDialog from "./AddKeyDialog";

type Props = Omit<ComponentProps<typeof MultiSelect>, "options" | "value" | "onChange" | "ref"> & {
  value: string[];
  onChange: (ids: string[]) => void;
  /** The account's own keys. */
  keys: SSHKey[];
  onAdded: (key: SSHKey) => void;
};

/** Chooses among the account's keys by id; a key registered from here is chosen at once. */
export const SSHKeySelect = forwardRef<HTMLInputElement, Props>(function SSHKeySelect({ keys, onAdded, value, onChange, ...control }, ref) {
  const { t } = useTranslation("computeContainers");
  const [adding, setAdding] = useState(false);
  return (
    <div className="flex items-start gap-2">
      <MultiSelect ref={ref} {...control} className="flex-1" value={value} onChange={onChange} placeholder={t(keys.length ? "keys.choose" : "keys.noneYet")}
        options={keys.map((key) => ({ value: String(key.id), label: key.name, detail: key.fingerprint }))} />
      <Button type="button" variant="secondary" onClick={() => setAdding(true)}>{t("keys.add")}</Button>
      {adding && <AddKeyDialog onClose={() => setAdding(false)} onDone={(key) => { onAdded(key); onChange([...value, String(key.id)]); }} />}
    </div>
  );
});
