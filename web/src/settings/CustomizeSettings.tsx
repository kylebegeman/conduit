import { useState } from "react";
import { reloadOverrideStylesheets, saveUIConfig } from "../api";
import { DescriptionList } from "../iris/patterns";
import { Button, SettingsRow, SettingsSection, TextArea } from "../iris/react";
import { useConduit } from "../store";
import { useDraft, useUnsavedChanges } from "./useDraft";

const THEME_EXAMPLE = `:root {
  /* Any Iris token can be set here. */
  --iris-accent: #0a6b5c;
  --iris-radius: 8px;
  --iris-font-body: "Satoshi", sans-serif;
}`;

/** The files behind the dashboard's look. They are plain text, made for editing. */
export function CustomizeSettings() {
  const { data, notify, reload } = useConduit();
  const theme = useDraft(data.ui.themeCss, data.ui.overridesDir);
  const custom = useDraft(data.ui.customCss, data.ui.overridesDir);
  const [saving, setSaving] = useState<"theme" | "custom" | null>(null);
  const directory = data.ui.overridesDir || "~/.config/conduit/ui";
  useUnsavedChanges(theme.dirty || custom.dirty, !!saving);

  async function save(file: "theme" | "custom") {
    const editor = file === "theme" ? theme : custom;
    if (data.readOnly || editor.conflict || !editor.dirty || saving) return;
    setSaving(file);
    try {
      await saveUIConfig(data.csrfToken, file === "theme" ? { themeCss: theme.draft } : { customCss: custom.draft });
      reloadOverrideStylesheets();
      await reload();
      editor.discard();
      notify({ message: `Saved ${file}.css`, tone: "ok" });
    } catch (cause) {
      notify({
        message: `Could not save ${file}.css`,
        description: cause instanceof Error ? cause.message : undefined,
        tone: "danger",
      });
    } finally {
      setSaving(null);
    }
  }

  return (
    <>
      <SettingsSection
        title="Files"
        description="Conduit reads appearance settings and custom CSS from this directory on reload."
      >
        <SettingsRow title={directory} description="Created the first time something is saved.">
          <DescriptionList>
              <dt className="cd-code">layout.json</dt>
              <dd>Title, theme, accent color, density and tabs</dd>
              <dt className="cd-code">theme.css</dt>
              <dd>Design tokens: colors, radius, fonts, spacing</dd>
              <dt className="cd-code">custom.css</dt>
              <dd>Any other CSS, loaded last</dd>
          </DescriptionList>
        </SettingsRow>
      </SettingsSection>

      <SettingsSection title="Tokens" description="Override any design token. The whole dashboard is built from them.">
        <SettingsRow title="theme.css">
          <div className="cd-editor">
            <TextArea
              label="theme.css"
              className="cd-code"
              rows={9}
              spellCheck={false}
              placeholder={THEME_EXAMPLE}
              value={theme.draft}
              disabled={data.readOnly || !!saving}
              onChange={(event) => theme.change(event.target.value)}
            />
            <div className="cd-editor-actions">
              <Button onClick={() => theme.change(THEME_EXAMPLE)} disabled={data.readOnly || !!saving || Boolean(theme.draft.trim())}>
                Insert example
              </Button>
              {theme.conflict ? <span className="cd-row-note" role="alert">File changed on disk. Discard to reload it.</span> : null}
              {theme.dirty ? <Button disabled={data.readOnly || !!saving} onClick={theme.discard}>Discard</Button> : null}
              <Button
                variant="primary"
                pending={saving === "theme"}
                pendingLabel="Saving"
                disabled={data.readOnly || !!saving || !theme.dirty || theme.conflict}
                onClick={() => void save("theme")}
              >
                Save theme.css
              </Button>
            </div>
          </div>
        </SettingsRow>
      </SettingsSection>

      <SettingsSection title="Extra CSS" description="Rules for anything tokens cannot reach. Conduit's own classes start with cd-.">
        <SettingsRow title="custom.css">
          <div className="cd-editor">
            <TextArea
              label="custom.css"
              className="cd-code"
              rows={7}
              spellCheck={false}
              placeholder={".cd-verdict h1 {\n  font-size: 40px;\n}"}
              value={custom.draft}
              disabled={data.readOnly || !!saving}
              onChange={(event) => custom.change(event.target.value)}
            />
            <div className="cd-editor-actions">
              {custom.conflict ? <span className="cd-row-note" role="alert">File changed on disk. Discard to reload it.</span> : null}
              {custom.dirty ? <Button disabled={data.readOnly || !!saving} onClick={custom.discard}>Discard</Button> : null}
              <Button
                variant="primary"
                pending={saving === "custom"}
                pendingLabel="Saving"
                disabled={data.readOnly || !!saving || !custom.dirty || custom.conflict}
                onClick={() => void save("custom")}
              >
                Save custom.css
              </Button>
            </div>
          </div>
        </SettingsRow>
      </SettingsSection>

      <SettingsSection title="Source">
        <SettingsRow
          title="Changing the dashboard itself"
          description="The source lives in web/ in the Conduit repository. web/AGENT_GUIDE.md maps every file, and adding a tab or a settings section is one file plus one line."
        />
      </SettingsSection>
    </>
  );
}
