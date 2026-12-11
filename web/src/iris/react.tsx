// Conduit's entrypoint to the Iris components copied into this folder.
// It mirrors Iris's own `react.tsx`, trimmed to the families Conduit uses.
// To bring another Iris component across, copy its source file here and export it below.
export { type Tone } from "./internal/shared.js";
export { useRetained } from "./hooks/use-retained.js";
export { useMediaQuery } from "./hooks/use-media-query.js";
export { Button, IconButton } from "./components/actions/index.js";
export { Badge, Notice, EmptyState, StatusIndicator } from "./components/feedback/index.js";
export { type FieldProps, Field, type TextAreaProps, TextArea, Switch, Reveal } from "./components/fields/index.js";
export { type SegmentedOption, SegmentedControl, type TabOption, Tabs } from "./components/segmented/index.js";
export { Avatar } from "./components/avatar/index.js";
export { spectrumColor } from "./spectrum.js";
export { Dialog } from "./components/dialog/index.js";
export { KeyboardKey, KeyboardShortcut } from "./components/shortcuts/index.js";
export { SettingsSection, SettingsRow } from "./components/settings/index.js";
export { Checkbox, ChoiceGroup, type RadioOption, RadioGroup, type SelectOption, Select } from "./components/choices/index.js";
export { Icon, type IconName } from "./icons.js";
export { ToastRegion, useToast, type ToastOptions } from "./toast.js";
export { CommandPalette, type CommandPaletteItem } from "./command-palette.js";
export { MetricCard, SectionCard } from "./overview.js";
export { SearchField, StatusDot, StatusLabel, DescriptionList } from "./patterns.js";
export { RenderBoundary } from "./render-boundary.js";
export { CapacityMeter, DataTable, EventList, CopyBlock, type DataColumn, type DataSort, type EventListItem } from "./dashboard.js";
export { TimeSeriesChart, ChangeBar, type TimeSeriesPoint, type TimeSeries } from "./time-series.js";
export { AnimatedNumber } from "./instruments.js";
export { Tooltip } from "./tooltip.js";
export { Spinner, Skeleton, LoadingRegion } from "./loading.js";
