import CloudDownload from "@hugeicons/core-free-icons/CloudDownloadIcon";
import File01 from "@hugeicons/core-free-icons/File01Icon";
import Folder01 from "@hugeicons/core-free-icons/Folder01Icon";
import FolderAdd from "@hugeicons/core-free-icons/FolderAddIcon";
import Link01 from "@hugeicons/core-free-icons/Link01Icon";
import CheckmarkCircle from "@hugeicons/core-free-icons/CheckmarkCircle02Icon";
import Rocket from "@hugeicons/core-free-icons/Rocket01Icon";
import { createHugeIcon } from "../../lib/huge-icon";

/** Icons of the model and storage pages that the console's own set does not have. */
export const DownloadIcon = createHugeIcon(CloudDownload);
export const FolderIcon = createHugeIcon(Folder01);
export const FileIcon = createHugeIcon(File01);
export const LinkIcon = createHugeIcon(Link01);
export const FolderAddIcon = createHugeIcon(FolderAdd);
export const DoneIcon = createHugeIcon(CheckmarkCircle);
export const DeployIcon = createHugeIcon(Rocket);
