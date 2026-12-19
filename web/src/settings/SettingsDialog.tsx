import { Suspense } from "react";
import { Dialog, Icon, RenderBoundary, Skeleton, Tabs, Notice, Button, useMediaQuery, useRetained } from "../iris/react";
import { useConduit } from "../store";
import { SETTINGS } from "./index";

/** The settings window: sections down the side, one section's rows on the right. */
export function SettingsDialog() {
  const { data, settings, openSettings, closeSettings } = useConduit();
  const narrow = useMediaQuery("(width < 760px)");
  const retained = useRetained(settings);
  const active = SETTINGS.some((section) => section.id === retained) ? retained! : SETTINGS[0]!.id;
  return (
    <Dialog
      open={settings !== null}
      size="xl"
      className="cd-settings"
      title={data.readOnly ? "Settings (read only)" : "Settings"}
      closeLabel="Close settings"
      onClose={closeSettings}
    >
      <Suspense fallback={<Skeleton lines={5} height="24px" />}>
        <Tabs
          label="Settings sections"
          orientation={narrow ? "horizontal" : "vertical"}
          tabs={SETTINGS.map((section) => ({
            value: section.id,
            label: section.label,
            icon: <Icon name={section.icon} size={16} />,
          }))}
          value={active}
          onChange={openSettings}
        >
          {(id) => {
            const Section = SETTINGS.find((section) => section.id === id)?.component;
            return Section ? (
              <RenderBoundary
                resetKey={id}
                fallback={(retry) => (
                  <Notice tone="danger" role="alert" action={<Button size="sm" variant="outline" onClick={retry}>Try again</Button>}>
                    This section could not be shown.
                  </Notice>
                )}
              >
                <Section />
              </RenderBoundary>
            ) : null;
          }}
        </Tabs>
      </Suspense>
    </Dialog>
  );
}
