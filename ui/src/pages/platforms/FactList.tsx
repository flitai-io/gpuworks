import type { ReactNode } from "react";

/**
 * What an object is, laid out flat as "label value" pairs: two columns where
 * the space allows, one where it does not. Labels are muted and of one width,
 * values in body text; the space is the nearest size container.
 */
export default function FactList({ facts }: { facts: Array<[string, ReactNode]> }) {
  return (
    <dl className="detail-extra max-w-[880px]">
      {facts.map(([name, value]) => (
        <div key={name}>
          <dt>{name}</dt>
          <dd>{value}</dd>
        </div>
      ))}
    </dl>
  );
}
