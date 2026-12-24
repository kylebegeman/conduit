import { Button, Icon, IconButton, Notice, SegmentedControl, SettingsRow, SettingsSection, Switch } from "../iris/react";
import { isOwn, orderedTabs, VIEWS, visibleTabs } from "../prefs";
import { useConduit } from "../store";
import { TAB_META } from "../tabs/meta";
import type { LayoutConfig } from "../types";
import { AccentPicker } from "./AccentPicker";
import { CustomizeSettings } from "./CustomizeSettings";
import { useDraft, useUnsavedChanges } from "./useDraft";

/** How the dashboard looks everywhere it is opened. Every change is saved as it is made. */
export function GeneralSettings() {
  const { data, shared, layout, saveLayout, showHere } = useConduit();
  const set = (patch: Partial<LayoutConfig>) => void saveLayout(patch);
  const title = useDraft(shared.title, "");
  useUnsavedChanges(title.dirty, false);
  const saveTitle = () => {
    if (title.conflict || !title.dirty) return;
    if (title.draft.trim()) set({ title: title.draft.trim() });
    title.discard();
  };
  const known = TAB_META.map((tab) => tab.id);
  const order = orderedTabs(shared, known);
  const shown = visibleTabs(shared, known);
  const move = (id: string, by: number) => {
    const next = [...order];
    const from = next.indexOf(id), to = from + by;
    if (to < 0 || to >= next.length) return;
    [next[from], next[to]] = [next[to]!, next[from]!];
    set({ tabs: next });
  };
  // What this device shows can differ from what is saved here, and then the page says so.
  const own = (key: "appearance" | "view", word: string) => isOwn(key, shared) ? (
    <p className="cd-own">This device shows {word}. <button type="button" className="cd-link" onClick={() => showHere({ [key]: shared[key] })}>Use the choice above here too</button></p>
  ) : null;
  return (
    <>
      {data.ui.layoutError ? (
        <Notice tone="warn" role="alert" icon={<Icon name="triangle-alert" size={16} />}>
          layout.json has a mistake in it, so the dashboard shows its defaults and saves nothing over the file. Correct or delete it to go on. The mistake: {data.ui.layoutError}.
        </Notice>
      ) : null}
      <SettingsSection title="Look" description={data.readOnly ? "Changes here last until you reload the page." : "These apply on every device. The theme button and the view switch change only the device you press them on."}>
        <SettingsRow title="Theme" status={own("appearance", layout.appearance === "system" ? "the system theme" : `the ${layout.appearance} theme`)}
          control={<SegmentedControl label="Theme" value={shared.appearance} fit="content" onChange={(appearance) => set({ appearance })}
            options={[{ value: "system", label: "System" }, { value: "light", label: "Light" }, { value: "dark", label: "Dark" }]} />} />
        <SettingsRow title="Accent color" description="Green, amber and red already mean something here, so the choices leave them out.">
          <AccentPicker value={shared.accent} onChange={(accent) => set({ accent })} />
        </SettingsRow>
        <SettingsRow title="First drawing" description={VIEWS.find((view) => view.id === shared.view)?.description} status={own("view", VIEWS.find((view) => view.id === layout.view)?.label.toLowerCase() ?? "")}
          control={<SegmentedControl label="First drawing" value={shared.view} fit="content" options={VIEWS.map((view) => ({ value: view.id, label: view.label }))} onChange={(view) => set({ view })} />} />
        <SettingsRow title="Drawing area" description="Keep the drawings on a dark band, whatever the theme."
          control={<SegmentedControl label="Drawing area" value={shared.masthead} fit="content" onChange={(masthead) => set({ masthead })}
            options={[{ value: "match", label: "Match the theme" }, { value: "dark", label: "Always dark" }]} />} />
        <SettingsRow title="Density"
          control={<SegmentedControl label="Density" value={shared.density} fit="content" onChange={(density) => set({ density })}
            options={[{ value: "comfortable", label: "Comfortable" }, { value: "compact", label: "Compact" }]} />} />
        <SettingsRow title="Left or used" description="Count down what is left, or count up what has been used."
          control={<SegmentedControl label="Left or used" value={shared.showRemaining ? "left" : "used"} fit="content" onChange={(side) => set({ showRemaining: side === "left" })}
            options={[{ value: "left", label: "Left" }, { value: "used", label: "Used" }]} />} />
        <SettingsRow title="Dashboard name" description="Shown in the header and on the browser tab."
          status={title.conflict ? <p role="alert">The name changed elsewhere. Discard yours to load it.</p> : null}
          control={
            <>
              <input className="iris-field cd-input" aria-label="Dashboard name" value={title.draft} maxLength={40}
                onChange={(event) => title.change(event.target.value)} onBlur={saveTitle} onKeyDown={(event) => event.key === "Enter" && event.currentTarget.blur()} />
              {title.conflict ? <Button onClick={title.discard}>Discard</Button> : null}
            </>
          } />
      </SettingsSection>

      <SettingsSection title="Pages" description="Which pages the header shows, and in what order. A link to a hidden page still opens it.">
        {order.map((id, index) => {
          const tab = TAB_META.find((item) => item.id === id)!;
          const visible = !shared.hiddenTabs.includes(id);
          return (
            <SettingsRow key={id} title={tab.label} description={tab.description} icon={<Icon name={tab.icon} size={17} />}
              control={
                <>
                  <IconButton label={`Move ${tab.label} earlier`} size="sm" disabled={index === 0} onClick={() => move(id, -1)}><Icon name="arrow-up" size={16} /></IconButton>
                  <IconButton label={`Move ${tab.label} later`} size="sm" disabled={index === order.length - 1} onClick={() => move(id, 1)}><Icon name="arrow-down" size={16} /></IconButton>
                  <Switch label={`Show ${tab.label}`} checked={visible} disabled={visible && shown.length === 1}
                    onCheckedChange={(on) => set({ tabs: order, hiddenTabs: on ? shared.hiddenTabs.filter((item) => item !== id) : [...shared.hiddenTabs, id] })} />
                </>
              } />
          );
        })}
        <SettingsRow title="Opens on"
          control={<SegmentedControl label="Opens on" value={shown.includes(shared.defaultTab) ? shared.defaultTab : shown[0]!} fit="content" onChange={(defaultTab) => set({ defaultTab })}
            options={shown.map((id) => ({ value: id, label: TAB_META.find((item) => item.id === id)!.label }))} />} />
      </SettingsSection>
      <CustomizeSettings />
    </>
  );
}
