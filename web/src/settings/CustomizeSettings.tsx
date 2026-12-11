import { useEffect, useRef, useState } from "react";
import { reloadOverrideStylesheets, saveUIConfig } from "../api";
import { DescriptionList } from "../iris/patterns";
import { Button, SettingsRow, SettingsSection, TextArea } from "../iris/react";
import { useConduit } from "../store";

const THEME_EXAMPLE = `:root {
  /* Any Iris token can be set here. */
  --iris-accent: #0a6b5c;
  --iris-radius: 8px;
  --iris-font-body: "Satoshi", sans-serif;
}`;

/** The files behind the dashboard's look. They are plain text, made for editing. */
export function CustomizeSettings() {
  const { data, notify, reload } = useConduit();
  const [theme, setTheme] = useState(data.ui.themeCss);
  const [custom, setCustom] = useState(data.ui.customCss);
  const [saving, setSaving] = useState<"theme" | "custom" | null>(null);
  const directory = data.ui.overridesDir || "~/.config/conduit/ui";

  // Follow edits made on disk while this window is open, unless there is unsaved typing.
  const synced = useRef({ theme: data.ui.themeCss, custom: data.ui.customCss });
  useEffect(() => {
    if (theme === synced.current.theme) setTheme(data.ui.themeCss);
    if (custom === synced.current.custom) setCustom(data.ui.customCss);
    synced.current = { theme: data.ui.themeCss, custom: data.ui.customCss };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data.ui.themeCss, data.ui.customCss]);

  async function save(file: "theme" | "custom") {
    setSaving(file);
    try {
      await saveUIConfig(data.csrfToken, file === "theme" ? { themeCss: theme } : { customCss: custom });
      reloadOverrideStylesheets();
      await reload();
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
        description="Everything you change in Settings is written here. Edit the files directly, or ask a coding agent to; the dashboard reads them on reload, with no rebuild."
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
              value={theme}
              onChange={(event) => setTheme(event.target.value)}
            />
            <div className="cd-editor-actions">
              <Button onClick={() => setTheme(THEME_EXAMPLE)} disabled={Boolean(theme.trim())}>
                Insert example
              </Button>
              <Button
                variant="primary"
                pending={saving === "theme"}
                pendingLabel="Saving"
                disabled={theme === data.ui.themeCss}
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
              value={custom}
              onChange={(event) => setCustom(event.target.value)}
            />
            <div className="cd-editor-actions">
              <Button
                variant="primary"
                pending={saving === "custom"}
                pendingLabel="Saving"
                disabled={custom === data.ui.customCss}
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
