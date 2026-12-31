import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { DropdownContent, DropdownMenu, DropdownTrigger } from "@/components/ui/dropdown";
import { MenuItem } from "@/components/ui/menu-item";
import { COLOR_PREFERENCES, setColorPreference, useColorMode, useColorPreference } from "../theme/colorMode";
import { ConsoleIcon } from "../ui-kit/consoleIcons";

const icons = { light: ConsoleIcon.lightMode, dark: ConsoleIcon.darkMode, system: ConsoleIcon.systemMode };

/** ColorModeSwitcher chooses light, dark or the system's theme, for this browser. Its icon is the theme shown. */
export default function ColorModeSwitcher({ light = false }: { light?: boolean }) {
  const { t } = useTranslation("colorMode");
  const preference = useColorPreference();
  const Icon = icons[useColorMode()];
  return (
    <DropdownMenu>
      <DropdownTrigger
        render={(
          <Button variant={light ? "ghost" : "secondary"} size="md" iconOnly aria-label={t("switch")} title={t("switch")}>
            <Icon />
          </Button>
        )}
      />
      <DropdownContent align="end" checkedIndex={COLOR_PREFERENCES.indexOf(preference)}>
        {COLOR_PREFERENCES.map((option, index) => (
          <MenuItem
            key={option}
            index={index}
            icon={icons[option]}
            label={t(option)}
            checked={option === preference}
            onSelect={() => setColorPreference(option)}
          />
        ))}
      </DropdownContent>
    </DropdownMenu>
  );
}
