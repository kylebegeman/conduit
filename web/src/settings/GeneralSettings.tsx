import { useDraft, useUnsavedChanges } from "./useDraft";
import { Button, Icon, IconButton, SegmentedControl, SettingsRow, SettingsSection, Switch } from "../iris/react";
import { VIEWS, orderedTabs, visibleTabs } from "../prefs";
import { useConduit } from "../store";
import { AccentPicker } from "./AccentPicker";
import { TAB_META } from "../tabs/meta";
import type { LayoutConfig } from "../types";

/** How the dashboard looks, its accent color and which tabs it shows. Every change saves as it is made. */
export function GeneralSettings() {
  const { data, layout, saveLayout } = useConduit();
  const set = (patch: Partial<LayoutConfig>) => void saveLayout({ ...layout, ...patch });
  const title = useDraft(layout.title, "");
  useUnsavedChanges(title.dirty, false);
  const saveTitle = () => {
    if (title.conflict || !title.dirty) return;
    if (title.draft.trim()) set({ title: title.draft.trim() });
    title.discard();
  };

  const known = TAB_META.map((tab) => tab.id);
  const order = orderedTabs(layout, known);
  const shown = visibleTabs(layout, known);

  const move = (id: string, by: number) => {
    const next = [...order];
    const from = next.indexOf(id);
    const to = from + by;
    if (to < 0 || to >= next.length) return;
    [next[from], next[to]] = [next[to]!, next[from]!];
    set({ tabs: next });
  };
  const toggle = (id: string, on: boolean) => {
    const hidden = on ? layout.hiddenTabs.filter((item) => item !== id) : [...layout.hiddenTabs, id];
    set({ tabs: order, hiddenTabs: hidden });
  };

  return (
    <>
      <SettingsSection title="Appearance" description={data.readOnly ? "Appearance changes last until you reload this page." : "Saved with Conduit, so every browser on this machine matches."}>
        <SettingsRow
          title="Theme"
          description="Follows the system until you choose. The button in the top bar swaps light and dark."
          control={
            <SegmentedControl
              label="Theme"
              value={layout.appearance}
              fit="content"
              options={[
                { value: "system", label: "System" },
                { value: "light", label: "Light" },
                { value: "dark", label: "Dark" },
              ]}
              onChange={(appearance) => set({ appearance })}
            />
          }
        />
        <SettingsRow
          title="Accent color"
          description="Colors buttons, selection and the pool board. Green, amber and red already mark status, so the presets avoid them."
        >
          <AccentPicker value={layout.accent} onChange={(accent) => set({ accent })} />
        </SettingsRow>
        <SettingsRow title="Allowance view" description="How the allowance is drawn at the top of the page. The same switch sits beside it there.">
          <SegmentedControl
            label="Allowance view"
            value={layout.view}
            fit="content"
            options={VIEWS.map((view) => ({ value: view.id, label: view.label }))}
            onChange={(view) => set({ view })}
          />
        </SettingsRow>
        <SettingsRow
          title="Top band"
          description="Let the top of the page follow the theme, or keep it dark in either theme."
          control={
            <SegmentedControl
              label="Top band"
              value={layout.masthead}
              fit="content"
              options={[
                { value: "match", label: "Match theme" },
                { value: "dark", label: "Always dark" },
              ]}
              onChange={(masthead) => set({ masthead })}
            />
          }
        />
        <SettingsRow
          title="Density"
          description="Compact fits more rows on screen."
          control={
            <SegmentedControl
              label="Density"
              value={layout.density}
              fit="content"
              options={[
                { value: "comfortable", label: "Comfortable" },
                { value: "compact", label: "Compact" },
              ]}
              onChange={(density) => set({ density })}
            />
          }
        />
        <SettingsRow
          title="Allowance figures"
          description="Count down what is left, or count up what has been used."
          control={
            <SegmentedControl
              label="Allowance figures"
              value={layout.showRemaining ? "left" : "used"}
              fit="content"
              options={[
                { value: "left", label: "Left" },
                { value: "used", label: "Used" },
              ]}
              onChange={(side) => set({ showRemaining: side === "left" })}
            />
          }
        />
      </SettingsSection>

      <SettingsSection title="Tabs" description="Which data views appear on the page, and in what order.">
        {order.map((id, index) => {
          const tab = TAB_META.find((item) => item.id === id)!;
          const visible = !layout.hiddenTabs.includes(id);
          return (
            <SettingsRow
              key={id}
              title={tab.label}
              description={tab.description}
              control={
                <>
                  <IconButton label={`Move ${tab.label} earlier`} size="sm" disabled={index === 0} onClick={() => move(id, -1)}>
                    <Icon name="arrow-up" size={16} />
                  </IconButton>
                  <IconButton
                    label={`Move ${tab.label} later`}
                    size="sm"
                    disabled={index === order.length - 1}
                    onClick={() => move(id, 1)}
                  >
                    <Icon name="arrow-down" size={16} />
                  </IconButton>
                  <Switch
                    label={`Show ${tab.label}`}
                    checked={visible}
                    // The page always keeps one tab.
                    disabled={visible && shown.length === 1}
                    onCheckedChange={(on) => toggle(id, on)}
                  />
                </>
              }
            />
          );
        })}
        <SettingsRow title="Opens on" description="The tab shown when the dashboard loads.">
          <SegmentedControl
            label="Opening tab"
            value={shown.includes(layout.defaultTab) ? layout.defaultTab : shown[0]!}
            fit="content"
            options={shown.map((id) => ({ value: id, label: TAB_META.find((item) => item.id === id)!.label }))}
            onChange={(defaultTab) => set({ defaultTab })}
          />
        </SettingsRow>
      </SettingsSection>

      <SettingsSection title="Name">
        <SettingsRow
          title="Dashboard title"
          description="Shown in the top bar and on the browser tab."
          control={
            <>
              <input
                className="iris-field cd-input"
                aria-label="Dashboard title"
                value={title.draft}
                maxLength={40}
                onChange={(event) => title.change(event.target.value)}
                onBlur={saveTitle}
                onKeyDown={(event) => event.key === "Enter" && event.currentTarget.blur()}
              />
              {title.conflict ? <Button onClick={title.discard}>Discard</Button> : null}
            </>
          }
          status={title.conflict ? <p role="alert">Title changed elsewhere. Discard to reload it.</p> : null}
        />
      </SettingsSection>
    </>
  );
}
