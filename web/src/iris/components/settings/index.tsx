import { type ReactNode, useId } from "react";

// SettingsSection/Row follow Loom's provider editor geometry and named slots.
export function SettingsSection({
  title,
  description,
  icon,
  action,
  children,
}: {
  title: string;
  description?: string;
  icon?: ReactNode;
  action?: ReactNode;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <section className="iris-settings-section" aria-labelledby={id}>
      <header>
        {icon}
        <div>
          <h2 id={id}>{title}</h2>
          {description ? <p>{description}</p> : null}
        </div>
        {action}
      </header>
      <div className="iris-settings-rows">{children}</div>
    </section>
  );
}

export function SettingsRow({
  title,
  description,
  icon,
  status,
  control,
  children,
}: {
  title: string;
  description?: ReactNode;
  icon?: ReactNode;
  status?: ReactNode;
  control?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <div className="iris-settings-row">
      <div className="iris-settings-row-line">
        {icon ? <span className="iris-settings-row-icon">{icon}</span> : null}
        <div className="iris-settings-row-copy">
          <h3>{title}</h3>
          {description ? <p>{description}</p> : null}
          {status}
        </div>
        {control ? (
          <div className="iris-settings-row-control">{control}</div>
        ) : null}
      </div>
      {children ? (
        <div className="iris-settings-row-content">{children}</div>
      ) : null}
    </div>
  );
}
