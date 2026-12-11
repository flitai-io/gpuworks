# Manage the Console Menu

Administrators can arrange the left menu every user sees: put the pages used most at the top, hide entries nobody needs, give groups and entries the names a team uses, and add entries that open internal pages or outside systems. Users see the new menu the next time they open the console.

Only administrators of the default tenant can manage the menu (`settings.manage`). The menu decides only what navigation shows and does not change permissions: a hidden page can still be opened by its address, and pages and APIs check actions as usual. The other way round, the server also leaves out of each account's menu the pages its actions do not let it open (an account of a non-default tenant sees no nodes, settings or other platform pages, for example); that needs no configuration and does not show in the preview.

## Open Menu Management

Open **Settings → Menu**. The left side lists every group and entry of the current menu, hidden ones included. The right side is a preview: switch between **Admins** and **Users** to see the menu each will get after saving.

The top of the page shows who saved last and when. Changes take effect only after **Save**; leaving the page with unsaved changes asks first.

## Reorder and Move

- Drag an entry by the handle on its left: dropped on another entry it goes before that entry, and dropped on a group's heading it goes to the end of that group. Drag a group by its handle to reorder groups.
- Without a mouse, use each row's **Move up** and **Move down** buttons to reorder, and **Move to** to choose another group.

Built-in entries added by a later platform version appear at their default place, and your arrangement stays as it is.

## Show, Hide and Rename

- Use each row's switch to show or hide a group or an entry. Hiding a group hides its entries too.
- Click **Rename** and fill in the English and Chinese names. A language left empty shows the default name in that language.
- Click **Reset** to return an entry's name, visibility, roles and place to the default.

Administrators always keep **Settings** in their menu: its switch, its admin button and its group's switch cannot be turned off, so menu management can always be opened.

## Limit by Role

Each entry has an **Admins** and a **Users** button; pressed means that role sees the entry. You can only narrow what the entry allows: an entry for administrators only cannot be shown to users, and its button is unavailable.

## Add Groups and Entries

- **Add group**: fill in an English or Chinese name, at least one. A custom group can be edited and deleted; deleting it deletes its custom entries and sends built-in entries back to their default groups. Built-in groups cannot be deleted, only hidden.
- **Add entry**: fill in the names, choose the group and an icon, then choose what it opens:
  - **Web address**: a full address starting with `http://` or `https://`, opened in a new tab.
  - **Console page**: a path in the console, such as `/deployments`, `/nodes?status=offline` or `/settings#menu`.

**Add** asks the server to check the entry; an invalid address, or a path that is no console page, is reported below the field.

## Start Page

Under **Start page**, choose the page that opens after sign-in. A user who does not see the chosen page gets the default, Overview; a user who does not see Overview either gets the first page of their menu.

## Save, Conflicts and Reset

- **Save** applies all changes in one operation. Only what differs from the default menu is stored.
- If another administrator saved the menu after you opened the page, your save is refused. Choose **Reload and keep my changes** to apply your changes on top of their menu and save again, or reload and discard your changes.
- **Reset to default** deletes all customization, custom groups and entries included, after you confirm.

## Entries from Extensions

Entries that server extensions add to the menu can be moved, hidden and renamed like built-in ones. When an extension is uninstalled, its entries leave the menu and your changes to them are kept; they come back as they were when the extension is installed again, and **Reset to default** deletes them too. Menu entries that console extensions bring themselves do not go through the server, do not appear in menu management, and show as the extension defines them.

## Related Reference

- [REST API: Console menu](../reference/api.md#控制台菜单)
- [ADR 0111: Console menu management](../adr/0111-console-menu-management.md)

<!-- translation-source-sha256: 357eefd50546f0963fef887ee1c6b0d8481b0964b089dde7f276aba739e51b28 # Manage the Console Menu -->

<!-- translation-source-sha256: 2c22506f158bed273f5150c18ba362cd017dca09b09fbe5c48723038e348ba72 ## Open Menu Management -->

<!-- translation-source-sha256: b5dfb45d107354a1d3e231edb530ca8bb3854d1dda4f2feadb732e0780159502 ## Reorder and Move -->

<!-- translation-source-sha256: 5ea60c47417d4c0761266df0de14b29146a4e89175bef396c39e187d0a6fdbb7 ## Show, Hide and Rename -->

<!-- translation-source-sha256: 14ae64bf29a27348b64b3d551d8a8f2648a9d98342f4be33bfa08a6683970b81 ## Limit by Role -->

<!-- translation-source-sha256: 1ae880cfb0db26f6236fe4ca3d182b1e8ae3683745374db93d02af9941de9302 ## Add Groups and Entries -->

<!-- translation-source-sha256: 01a8192a8bb7f8e46d8bde834c1ea37938d1ce1103959b501141214ca90e7aa1 ## Start Page -->

<!-- translation-source-sha256: 05b86caaa31cc86c367d933baa79b89c19c8924a884c0aa1c7cc59e2160fc6b2 ## Save, Conflicts and Reset -->

<!-- translation-source-sha256: dd3c8fc48084911451d1fa6d57fcb3ffda22f2407fbdd9237d4ec2193e4585c6 ## Entries from Extensions -->

<!-- translation-source-sha256: 0e66d1a0dfa8e68f78d06b7f72aa5a77f08a12927a67340c33b9bb68bebd0d67 ## Related Reference -->
