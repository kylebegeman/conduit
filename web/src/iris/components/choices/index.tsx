import { createContext, useId, useRef, useContext, useLayoutEffect, type ReactNode, useMemo } from "react";
import { classes } from "../../internal/shared.js";
import { Icon } from "../../icons.js";

/** A group's error marks each choice inside it invalid, so every box shows the problem. */
const ChoiceGroupContext = createContext<{ invalid: boolean }>({ invalid: false });

/**
 * One native checkbox or radio beside its label, with an optional description and error.
 * The input stays the real control, transparent over the mark it draws, so labels, keys and
 * forms behave as the browser defines. The glyphs are Lucide's check and minus paths.
 */
function Choice({
  type,
  id,
  label,
  description,
  error,
  checked,
  onChange,
  indeterminate = false,
  disabled,
  shape,
  hideLabel = false,
  name,
  value,
  className,
}: {
  type: "checkbox" | "radio";
  id?: string;
  label: string;
  description?: string;
  error?: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  indeterminate?: boolean;
  disabled?: boolean;
  shape?: "square" | "round";
  hideLabel?: boolean;
  name?: string;
  value?: string;
  className?: string;
}) {
  const generated = useId();
  const key = id ?? generated;
  const input = useRef<HTMLInputElement>(null);
  const group = useContext(ChoiceGroupContext);
  const mixed = type === "checkbox" && indeterminate;
  // indeterminate is a property with no attribute, and a click clears it, so every render reapplies it.
  useLayoutEffect(() => {
    if (input.current) input.current.indeterminate = mixed;
  });
  const describedBy = [description ? `${key}-description` : "", error ? `${key}-error` : ""]
    .filter(Boolean)
    .join(" ");
  return (
    <div
      className={classes("iris-choice", className)}
      data-shape={shape === "round" ? "round" : undefined}
      data-label={hideLabel ? "hidden" : undefined}
    >
      <span className="iris-choice-control">
        <input
          ref={input}
          type={type}
          id={key}
          name={name}
          value={value}
          checked={checked}
          disabled={disabled}
          aria-invalid={error || group.invalid ? true : undefined}
          aria-describedby={describedBy || undefined}
          onChange={(event) => {
            onChange(event.currentTarget.checked);
            // The browser cleared indeterminate; until the host renders again, its prop still holds.
            event.currentTarget.indeterminate = mixed;
          }}
        />
        <span className="iris-choice-mark" aria-hidden="true">
          <svg
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth={3}
            strokeLinecap="round"
            strokeLinejoin="round"
            focusable="false"
          >
            {type === "radio" ? (
              <circle cx="12" cy="12" r="6" fill="currentColor" stroke="none" />
            ) : (
              <>
                <path className="iris-choice-check" d="M20 6 9 17l-5-5" />
                <path className="iris-choice-dash" d="M5 12h14" />
              </>
            )}
          </svg>
        </span>
      </span>
      <div className="iris-choice-text">
        <label className={classes("iris-choice-label", hideLabel && "iris-sr-only")} htmlFor={key}>
          {label}
        </label>
        {description ? (
          <p id={`${key}-description`} className={classes("iris-choice-description", hideLabel && "iris-sr-only")}>
            {description}
          </p>
        ) : null}
        {error ? (
          <p id={`${key}-error`} className="iris-help" role="alert">
            {error}
          </p>
        ) : null}
      </div>
    </div>
  );
}

/**
 * A native checkbox with a visible label, an optional description and an error. The host
 * holds `checked` and `indeterminate`. `shape="round"` is a task's complete control, and
 * `hideLabel` is only for rows whose adjacent visible text already names the control.
 */
export function Checkbox({
  label,
  description,
  error,
  checked,
  onCheckedChange,
  indeterminate,
  disabled,
  shape = "square",
  hideLabel,
  id,
  name,
  value,
  className,
}: {
  label: string;
  /** Shown under the label and announced as the control's description. */
  description?: string;
  /** Shown under the checkbox as an alert, and marks it invalid. */
  error?: string;
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  /** The mixed state of a parent whose children are partly checked. Kept in sync with the input. */
  indeterminate?: boolean;
  disabled?: boolean;
  /** `round` is a task's complete control. */
  shape?: "square" | "round";
  /** Hides the label and description visually; both stay announced. Only beside visible text that names the control. */
  hideLabel?: boolean;
  id?: string;
  name?: string;
  value?: string;
  className?: string;
}) {
  return (
    <Choice
      type="checkbox"
      id={id}
      label={label}
      description={description}
      error={error}
      checked={checked}
      onChange={onCheckedChange}
      indeterminate={indeterminate}
      disabled={disabled}
      shape={shape}
      hideLabel={hideLabel}
      name={name}
      value={value}
      className={className}
    />
  );
}

/**
 * A fieldset whose visible legend names a set of choices, usually Checkboxes, with an optional
 * description and error. `disabled` disables every control inside it, as a fieldset does.
 */
export function ChoiceGroup({
  label,
  description,
  error,
  orientation = "vertical",
  disabled,
  children,
  className,
}: {
  /** The legend, always visible. */
  label: string;
  description?: string;
  /** Shown under the choices as an alert; every choice inside is marked invalid. */
  error?: string;
  orientation?: "vertical" | "horizontal";
  disabled?: boolean;
  children: ReactNode;
  className?: string;
}) {
  const id = useId();
  const invalid = Boolean(error);
  const context = useMemo(() => ({ invalid }), [invalid]);
  const describedBy = [description ? `${id}-description` : "", error ? `${id}-error` : ""]
    .filter(Boolean)
    .join(" ");
  return (
    <fieldset
      className={classes("iris-choice-group", className)}
      data-orientation={orientation}
      disabled={disabled}
      aria-describedby={describedBy || undefined}
    >
      <legend className="iris-label">{label}</legend>
      {description ? (
        <p id={`${id}-description`} className="iris-choice-group-description">
          {description}
        </p>
      ) : null}
      <div className="iris-choice-group-items">
        <ChoiceGroupContext.Provider value={context}>{children}</ChoiceGroupContext.Provider>
      </div>
      {error ? (
        <p id={`${id}-error`} className="iris-help" role="alert">
          {error}
        </p>
      ) : null}
    </fieldset>
  );
}

export type RadioOption<T extends string> = {
  value: T;
  label: string;
  description?: string;
  disabled?: boolean;
};

/**
 * Native radio buttons in a ChoiceGroup. The host holds `value`; `null` selects nothing.
 * Arrow keys move and select within the group, as the browser defines.
 */
export function RadioGroup<T extends string>({
  label,
  description,
  error,
  value,
  options,
  onChange,
  orientation,
  layout = "list",
  disabled,
  name,
  className,
}: {
  label: string;
  description?: string;
  error?: string;
  value: T | null;
  options: readonly RadioOption<T>[];
  onChange: (value: T) => void;
  orientation?: "vertical" | "horizontal";
  /** Cards make the whole choice label a comfortable click/touch target. */
  layout?: "list" | "cards";
  disabled?: boolean;
  /** The form field name. Defaults to a generated one, so each group moves on its own. */
  name?: string;
  className?: string;
}) {
  const generated = useId();
  const group = name ?? generated;
  return (
    <ChoiceGroup
      label={label}
      description={description}
      error={error}
      orientation={orientation}
      disabled={disabled}
      className={classes(className, layout === "cards" && "iris-choice-cards")}
    >
      {options.map((option) => (
        <Choice
          key={option.value}
          type="radio"
          name={group}
          value={option.value}
          label={option.label}
          description={option.description}
          disabled={option.disabled}
          checked={value === option.value}
          onChange={(checked) => {
            if (checked) onChange(option.value);
          }}
        />
      ))}
    </ChoiceGroup>
  );
}

export type SelectOption<T extends string = string> = { value: T; label: string; disabled?: boolean };

export type SelectOptionGroup<T extends string = string> = {
  label: string;
  options: readonly SelectOption<T>[];
};

/**
 * A styled native select with a visible label, a hint or error like Field's, and a chevron.
 * The host holds `value`; `""` shows the placeholder, a disabled empty first option. Groups
 * render as optgroups. For long or searchable lists, use a combobox instead.
 */
export function Select<T extends string>({
  shape = "rounded",
  label,
  hint,
  error,
  value,
  onChange,
  options,
  placeholder,
  disabled,
  required,
  id,
  name,
  className,
}: {
  shape?: "rounded" | "pill";
  /** Always visible, like Field's. Never label a select by its placeholder. */
  label: string;
  hint?: string;
  error?: string;
  value: T | "";
  onChange: (value: T) => void;
  options: readonly (SelectOption<T> | SelectOptionGroup<T>)[];
  /** A disabled empty first option, shown while `value` is `""`. */
  placeholder?: string;
  disabled?: boolean;
  required?: boolean;
  id?: string;
  name?: string;
  className?: string;
}) {
  const generated = useId();
  const key = id ?? generated;
  const help = error || hint;
  // A value that matches no option shows the empty first option, never whichever option the browser would pick.
  const known =
    value !== "" &&
    options.some((item) => ("options" in item ? item.options : [item]).some((option) => option.value === value));
  const current = known ? value : "";
  const hasEmptyOption=options.some(item=>("options" in item?item.options:[item]).some(option=>option.value===""));
  const option = (item: SelectOption<T>) => (
    <option key={item.value} value={item.value} disabled={item.disabled}>
      {item.label}
    </option>
  );
  return (
    <div className={classes("iris-select", className)}>
      <label className="iris-label" htmlFor={key}>
        {label}
      </label>
      <div className="iris-select-control">
        <select
          id={key}
          name={name}
          className="iris-field"
          data-shape={shape}
          value={current}
          disabled={disabled}
          required={required}
          aria-invalid={error ? true : undefined}
          aria-describedby={help ? `${key}-help` : undefined}
          onChange={(event) => onChange(event.currentTarget.value as T)}
        >
          {!hasEmptyOption && (placeholder !== undefined || current === "") ? (
            <option value="" disabled>
              {placeholder ?? ""}
            </option>
          ) : null}
          {options.map((item, index) =>
            "options" in item ? (
              <optgroup key={`${index}:${item.label}`} label={item.label}>
                {item.options.map(option)}
              </optgroup>
            ) : (
              option(item)
            ),
          )}
        </select>
        <Icon name="chevron-down" size={16} className="iris-select-chevron" />
      </div>
      {help ? (
        <p id={`${key}-help`} className="iris-help" role={error ? "alert" : undefined}>
          {help}
        </p>
      ) : null}
    </div>
  );
}
