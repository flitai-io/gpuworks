import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import PageHeader from "../../../components/PageHeader";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../../components/ui/table";
import { FramedTable } from "../../../ui-kit/FramedTable";
import { Segmented } from "../../../ui-kit/Segmented";
import { ComplexDiagram, SimpleDiagram } from "./TopologyDiagrams";

type Layout = "simple" | "complex";
type Lane = "edge" | "mgmt" | "serve" | "store" | "compute" | "host";
type Kind = "listen" | "auto" | "network" | "optional";

/** A setting the diagram numbers: what kind it is and the traffic it colours. */
interface Setting {
  n: number;
  kind: Kind;
  lane: Lane;
}

const SETTINGS: Record<Layout, Setting[]> = {
  simple: [
    { n: 1, kind: "listen", lane: "edge" },
    { n: 2, kind: "auto", lane: "mgmt" },
    { n: 3, kind: "network", lane: "compute" },
  ],
  complex: [
    { n: 1, kind: "listen", lane: "edge" },
    { n: 2, kind: "listen", lane: "edge" },
    { n: 3, kind: "listen", lane: "mgmt" },
    { n: 4, kind: "auto", lane: "mgmt" },
    { n: 5, kind: "network", lane: "serve" },
    { n: 6, kind: "network", lane: "store" },
    { n: 7, kind: "network", lane: "compute" },
    { n: 8, kind: "optional", lane: "host" },
  ],
};

const LEGEND: { key: string; lane: Lane; dashed?: boolean }[] = [
  { key: "external", lane: "edge" },
  { key: "management", lane: "mgmt" },
  { key: "serving", lane: "serve" },
  { key: "storageSync", lane: "store" },
  { key: "compute", lane: "compute" },
  { key: "hostAccess", lane: "host", dashed: true },
];

const refOf = (layout: Layout, n: number) => `${layout === "simple" ? "s" : "f"}${n}`;

/**
 * Two typical deployments drawn with the traffic each network carries, and a
 * table of every setting involved: where it is set, what it does and what it
 * does not decide. Pointing at a number on the diagram or a table row
 * highlights the other.
 */
function TopologyExamples() {
  const { t } = useTranslation("networks");
  const [layout, setLayout] = useState<Layout>("simple");
  const [lit, light] = useState<string | null>(null);
  const row = (n: number, field: string) => t(`topology.${layout}.rows.${n}.${field}`);

  const Diagram = layout === "simple" ? SimpleDiagram : ComplexDiagram;
  return (
    <section className="rounded-xl border border-border-subtle bg-surface-floating p-4">
      <h2 className="mb-4 text-body font-semibold text-fg-default">{t("topology.title")}</h2>
      <div className="net-topo">
        <span className="text-body text-fg-muted">{t("topology.description")}</span>
        <div className="flex flex-wrap items-center gap-4">
          <Segmented
            label={t("topology.title")}
            value={layout}
            onChange={(value) => { setLayout(value as Layout); light(null); }}
            options={[
              { value: "simple", label: t("topology.simple.tab") },
              { value: "complex", label: t("topology.complex.tab") },
            ]}
          />
          <div className="net-topo-legend" aria-label={t("topology.legend.title")}>
            {LEGEND.map((item) => (
              <span key={item.key} className={`net-topo-key lane-${item.lane}`}>
                <span className={`net-topo-swatch${item.dashed ? " dash" : ""}`} />
                {t(`topology.legend.${item.key}`)}
              </span>
            ))}
          </div>
        </div>
        <div>
          <h3 className="mb-2 text-body font-semibold text-fg-default">{t(`topology.${layout}.heading`)}</h3>
          <span className="text-body text-fg-muted">{t(`topology.${layout}.summary`)}</span>
        </div>
        <div className="net-topo-diagram">
          <Diagram t={t} lit={lit} light={light} />
        </div>
        <FramedTable className="min-w-[760px]">
          <TableHeader>
            <TableRow>
              <TableHead className="w-12">#</TableHead>
              <TableHead className="net-topo-setting">{t("topology.columns.setting")}</TableHead>
              <TableHead>{t("topology.columns.where")}</TableHead>
              <TableHead>{t("topology.columns.does")}</TableHead>
              <TableHead>{t("topology.columns.not")}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {SETTINGS[layout].map((s) => {
              const ref = refOf(layout, s.n);
              return (
                <TableRow key={ref} tabIndex={0} className={lit === ref ? "net-topo-lit" : ""}
                  onMouseEnter={() => light(ref)} onMouseLeave={() => light(null)} onFocus={() => light(ref)} onBlur={() => light(null)}>
                  <TableCell><span className="net-topo-num">{s.n}</span></TableCell>
                  <TableCell className="net-topo-setting"><span className={`net-topo-tag lane-${s.lane}`}>{t(`topology.kind.${s.kind}`)}</span>{row(s.n, "name")}</TableCell>
                  <TableCell><span className="text-fg-muted">{row(s.n, "where")}</span></TableCell>
                  <TableCell>{row(s.n, "does")}</TableCell>
                  <TableCell><span className="net-topo-not">{row(s.n, "not")}</span></TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </FramedTable>
      </div>
    </section>
  );
}

export default function NetworkTopologyGuide() {
  const { t } = useTranslation("networks");
  return (
    <>
      <PageHeader title={t("topology.guide")} parents={[<Link to="/networks">{t("title")}</Link>]} />
      <TopologyExamples />
    </>
  );
}
