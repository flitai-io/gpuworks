import { useState } from "react";

/**
 * The organization-avatar color of an app: white initial on one of the five
 * artwork shades, chosen by the app's name so it never changes with a
 * refresh or the console's language (docs/dev/ui.md, organization avatars).
 */
export function appIconColor(name: string): string {
  let hash = 0;
  for (const character of name.trim().toLowerCase()) hash = (Math.imul(hash, 31) + character.charCodeAt(0)) >>> 0;
  return `var(--organization-avatar-${[1, 2, 3, 4, 5][hash % 5]})`;
}

/** The first letter of the app's title, upper case; "?" for an empty one. */
export function appIconLetter(title: string): string {
  const first = Array.from(title.trim())[0];
  return first ? first.toUpperCase() : "?";
}

/**
 * AppIcon is an app's picture: its icon when the server gives an address
 * and it loads, else the first letter of its title on the color of its name.
 * It is decoration; the title beside it names the app.
 */
export default function AppIcon({ name, title, icon, size = 40 }: { name: string; title: string; icon?: string; size?: number }) {
  const [failed, setFailed] = useState(false);
  const box = { width: size, height: size };
  if (icon && !failed) {
    return <img src={icon} alt="" aria-hidden="true" data-app-icon="image" style={box} className="shrink-0 rounded-lg object-cover" onError={() => setFailed(true)} />;
  }
  return (
    <span aria-hidden="true" data-app-icon="letter" style={{ ...box, backgroundColor: appIconColor(name), color: "var(--organization-avatar-fg)", fontSize: Math.round(size * 0.45) }}
      className="inline-grid shrink-0 place-items-center rounded-lg font-semibold">
      {appIconLetter(title)}
    </span>
  );
}
