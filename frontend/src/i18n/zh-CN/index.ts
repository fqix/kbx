// Simplified Chinese dictionary, assembled from one file per UI area.
import type { Messages } from "..";
import { common } from "./common";
import { shell } from "./shell";
import { welcome } from "./welcome";
import { connection } from "./connection";
import { settings } from "./settings";
import { resource } from "./resource";
import { object } from "./object";
import { details } from "./details";
import { overview } from "./overview";
import { gpu } from "./gpu";
import { health } from "./health";
import { helm } from "./helm";
import { chat } from "./chat";
import { devnet } from "./devnet";
import { intercept } from "./intercept";

export const zhCN: Messages = { common, shell, welcome, connection, settings, resource, object, details, overview, gpu, health, helm, chat, devnet, intercept };
