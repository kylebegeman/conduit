import { Icon, Notice, Select, useMediaQuery } from "../iris/react";
import { useConduit } from "../store";
import { MOVED, SECTIONS, SETTINGS_META } from "./index";

/** Settings: the sections on the left, one of them on the right. */
export default function SettingsPage() {
  const { data, settings, openSettings } = useConduit();
  const narrow = useMediaQuery("(width < 860px)");
  const id = MOVED[settings ?? ""] ?? settings;
  const active = SETTINGS_META.find((section) => section.id === id) ?? SETTINGS_META[0]!;
  const Section = SECTIONS[active.id]!;
  return (
    <div className="cd-settings">
      <div className="cd-settings-nav">
        <h1>Settings</h1>
        {narrow ? (
          <Select label="Section" value={active.id} onChange={openSettings} options={SETTINGS_META.map(({ id: value, label }) => ({ value, label }))} />
        ) : (
          <nav aria-label="Settings">
            {SETTINGS_META.map((section) => (
              <button key={section.id} type="button" aria-current={section.id === active.id ? "page" : undefined} onClick={() => openSettings(section.id)}>
                <Icon name={section.icon} size={17} />{section.label}
              </button>
            ))}
          </nav>
        )}
      </div>
      <div className="cd-settings-body">
        <header><h2>{active.label}</h2><p>{active.description}.</p></header>
        {data.readOnly ? <Notice tone="info" icon={<Icon name="info" size={16} />}>This dashboard is read only. Changes are made from the dashboard on the computer Conduit runs on.</Notice> : null}
        <Section key={active.id} />
      </div>
    </div>
  );
}
