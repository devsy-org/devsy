import { type BrowserWindow, dialog, type MessageBoxOptions } from "electron"
import type { CLIError } from "../shared/cli-error.js"

export const WORKSPACE_UNTRUSTED = "workspace_untrusted"
export const TRUST_DECLINED_MESSAGE =
  "Devsy did not start the workspace because you did not trust its source."

const MAX_LINE = 300
const MAX_SETTINGS = 20

function printable(value: string): string {
  const clean = value.replace(/[\p{Cc}\p{Cf}]/gu, " ").trim()
  return clean.length > MAX_LINE ? `${clean.slice(0, MAX_LINE)}…` : clean
}

export function trustPrompt(error: CLIError): MessageBoxOptions | null {
  if (error.code !== WORKSPACE_UNTRUSTED) return null
  const source = printable(error.context?.source ?? "")
  const settings = (error.context?.settings ?? "")
    .split("\n")
    .map(printable)
    .filter(Boolean)
  if (!source || settings.length === 0) return null

  const listed = settings.slice(0, MAX_SETTINGS).map((line) => `• ${line}`)
  const hidden = settings.length - listed.length
  if (hidden > 0) listed.push(`• …and ${hidden} more`)

  return {
    type: "warning",
    title: "Trust this source?",
    message: `Do you trust ${source}?`,
    detail: [
      "It asks for access to this computer. It wants to:",
      "",
      ...listed,
      "",
      "Only continue if you trust its authors. Devsy will not ask again for this source.",
    ].join("\n"),
    buttons: ["Cancel", "Trust and remember"],
    defaultId: 0,
    cancelId: 0,
    noLink: true,
  }
}

export async function askToTrust(
  win: BrowserWindow | null,
  prompt: MessageBoxOptions,
): Promise<boolean> {
  const answer = win
    ? await dialog.showMessageBox(win, prompt)
    : await dialog.showMessageBox(prompt)
  return answer.response === 1
}
