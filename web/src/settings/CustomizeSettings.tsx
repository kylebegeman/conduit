import { useState } from "react";
import { reloadOverrideStylesheets, saveUIConfig } from "../api";
import { Button, TextArea } from "../iris/react";
import { useConduit } from "../store";
import { useDraft, useUnsavedChanges } from "./useDraft";

const THEME_EXAMPLE = `/* The second name is the drawing area while it is kept dark. */
:root, .iris-theme {
  /* Any Iris token can be set here. The first color is for the light theme. */
  --iris-accent: light-dark(#0a6b5c, #7fd1c0);
  --iris-radius: 8px;
  --iris-font-body: "Satoshi", sans-serif;
}`;
const FILES = {
  theme: { name: "theme.css", about: "Design tokens. The whole dashboard is built from them, in both themes.", rows: 9, example: THEME_EXAMPLE },
  custom: { name: "custom.css", about: "Any other rule, loaded last. Conduit's own classes start with cd-.", rows: 7, example: ".cd-headline h1 {\n  font-size: 44px;\n}" },
} as const;

/** The files behind the look. They are plain text, made for editing here, by hand or by an agent. */
export function CustomizeSettings() {
  const { data, settings } = useConduit();
  const directory = data.ui.overridesDir || "~/.config/conduit/ui";
  return (
    <details className="cd-advanced" open={settings === "customize" || undefined}>
      <summary>Theme tokens and CSS</summary>
      <p className="cd-say">
        Everything above is saved in <code className="cd-code">layout.json</code>. For anything else there are two more files, all in <code className="cd-code">{directory}</code>.
        They win over the built-in styles and take effect without a rebuild.
      </p>
      <Editor file="theme" />
      <Editor file="custom" />
      <p className="cd-say">To change the dashboard itself, start with <code className="cd-code">web/AGENT_GUIDE.md</code> in the Conduit repository. It says where everything is.</p>
    </details>
  );
}

function Editor({ file }: { file: keyof typeof FILES }) {
  const { data, notify, reload } = useConduit();
  const { name, about, rows, example } = FILES[file];
  const editor = useDraft(file === "theme" ? data.ui.themeCss : data.ui.customCss, data.ui.overridesDir);
  const [saving, setSaving] = useState(false);
  useUnsavedChanges(editor.dirty, saving);
  const off = data.readOnly || saving;
  async function save() {
    if (off || editor.conflict || !editor.dirty) return;
    setSaving(true);
    try {
      await saveUIConfig(data.csrfToken, file === "theme" ? { themeCss: editor.draft } : { customCss: editor.draft });
      reloadOverrideStylesheets();
      await reload();
      editor.discard();
      notify({ message: `${name} is saved`, tone: "ok" });
    } catch (cause) {
      notify({ message: `Could not save ${name}`, description: cause instanceof Error ? cause.message : undefined, tone: "danger" });
    } finally {
      setSaving(false);
    }
  }
  return (
    <div className="cd-editor">
      <TextArea label={name} hint={about} className="cd-code" rows={rows} spellCheck={false} placeholder={example} value={editor.draft} disabled={off} onChange={(event) => editor.change(event.target.value)} />
      <div>
        {editor.conflict ? <span className="cd-tone" data-tone="danger" role="alert">The file changed on disk. Discard yours to load it.</span> : null}
        {!editor.draft.trim() && !off ? <Button onClick={() => editor.change(example)}>Start from an example</Button> : null}
        {editor.dirty ? <Button disabled={off} onClick={editor.discard}>Discard</Button> : null}
        {editor.dirty ? <Button variant="primary" pending={saving} pendingLabel="Saving" disabled={data.readOnly || editor.conflict} onClick={() => void save()}>Save {name}</Button> : null}
      </div>
    </div>
  );
}
