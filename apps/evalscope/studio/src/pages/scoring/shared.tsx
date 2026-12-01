// Small helpers shared by the scoring pages (lists and editors).
import { DeleteOutlined } from "@ant-design/icons";
import { useQuery } from "@tanstack/react-query";
import { Button, Space, Tag } from "antd";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { getExtractor, getJudge } from "../../api/endpoints/custom";
import { ConfirmDelete } from "../../components/misc";

export const enc = encodeURIComponent;

export const qkExtractor = (id: string) => ["extractor", id] as const;
export const qkJudge = (id: string) => ["judge", id] as const;

export const useExtractor = (id: string | undefined) =>
  useQuery({ queryKey: qkExtractor(id ?? ""), queryFn: () => getExtractor(id!), enabled: !!id });
export const useJudge = (id: string | undefined) =>
  useQuery({ queryKey: qkJudge(id ?? ""), queryFn: () => getJudge(id!), enabled: !!id });

let keySeq = 0;
/** Stable React key for rows that have no identity of their own. */
export const nextKey = () => `r${++keySeq}`;

export function moveItem<T>(list: T[], from: number, to: number): T[] {
  if (to < 0 || to >= list.length || from === to) return list;
  const next = [...list];
  const [item] = next.splice(from, 1);
  next.splice(to, 0, item);
  return next;
}

/** "内置" + "只读" tags for the library objects shipped with the studio. */
export function BuiltinTags() {
  const { t } = useTranslation();
  return (
    <>
      <Tag color="geekblue">{t("common:builtin")}</Tag>
      <Tag>{t("common:readonly")}</Tag>
    </>
  );
}

/**
 * Row actions of the scoring library tables. Built-in rows are view + save-as
 * only, user rows add delete. `label` (the row's name) keeps every button
 * distinguishable for screen readers.
 */
export function LibraryActions({
  label,
  builtin,
  editTo,
  saveAsTo,
  onDelete,
}: {
  label: string;
  builtin: boolean;
  editTo: string;
  saveAsTo?: string;
  onDelete?: () => void | Promise<unknown>;
}) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  return (
    <Space size={0} wrap>
      <Button
        type="link"
        size="small"
        aria-label={`${builtin ? t("common:action.view") : t("common:action.edit")} ${label}`}
        onClick={() => navigate(editTo)}
      >
        {builtin ? t("common:action.view") : t("common:action.edit")}
      </Button>
      {saveAsTo ? (
        <Button
          type="link"
          size="small"
          aria-label={`${t("common:action.saveAs")} ${label}`}
          onClick={() => navigate(saveAsTo)}
        >
          {t("common:action.saveAs")}
        </Button>
      ) : null}
      {!builtin && onDelete ? (
        <ConfirmDelete onConfirm={onDelete}>
          <Button
            type="link"
            size="small"
            danger
            icon={<DeleteOutlined aria-hidden />}
            aria-label={`${t("common:action.delete")} ${label}`}
          >
            {t("common:action.delete")}
          </Button>
        </ConfirmDelete>
      ) : null}
    </Space>
  );
}
