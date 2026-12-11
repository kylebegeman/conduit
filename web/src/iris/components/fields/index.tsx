import { type InputHTMLAttributes, forwardRef, useId, type TextareaHTMLAttributes, type ReactNode } from "react";
import { classes } from "../../internal/shared.js";

export type FieldProps = InputHTMLAttributes<HTMLInputElement> & {
  /** Single-line geometry. Multiline editors keep their reading surface. */
  shape?: "rounded" | "pill";
  label: string;
  hint?: string;
  error?: string;
};

export const Field = forwardRef<HTMLInputElement, FieldProps>(function Field({
  shape = "rounded",
  label,
  hint,
  error,
  id,
  ...props
}: FieldProps, ref) {
  const generated = useId();
  const key = id ?? generated;
  return (
    <div>
      <label className="iris-label" htmlFor={key}>
        {label}
      </label>
      <input
        {...props}
        ref={ref}
        id={key}
        className={classes("iris-field", props.className)}
        data-shape={shape}
        data-autofocus={props.autoFocus ? "" : undefined}
        aria-invalid={error ? true : props["aria-invalid"]}
        aria-describedby={[props["aria-describedby"], hint || error ? `${key}-help` : undefined].filter(Boolean).join(" ") || undefined}
      />
      {hint || error ? (
        <p
          id={`${key}-help`}
          className="iris-help"
          role={error ? "alert" : undefined}
        >
          {error || hint}
        </p>
      ) : null}
    </div>
  );
});

export type TextAreaProps = TextareaHTMLAttributes<HTMLTextAreaElement> & {
  label: string;
  hint?: string;
  error?: string;
};

export const TextArea = forwardRef<HTMLTextAreaElement, TextAreaProps>(function TextArea({
  label,
  hint,
  error,
  id,
  ...props
}, ref) {
  const generated = useId();
  const key = id ?? generated;
  return (
    <div>
      <label className="iris-label" htmlFor={key}>
        {label}
      </label>
      <textarea
        {...props}
        ref={ref}
        id={key}
        className={classes("iris-field", props.className)}
        data-autofocus={props.autoFocus ? "" : undefined}
        aria-invalid={error ? true : props["aria-invalid"]}
        aria-describedby={[props["aria-describedby"], hint || error ? `${key}-help` : undefined].filter(Boolean).join(" ") || undefined}
      />
      {hint || error ? (
        <p id={`${key}-help`} className="iris-help" role={error ? "alert" : undefined}>
          {error || hint}
        </p>
      ) : null}
    </div>
  );
});

export function Switch({
  label,
  checked,
  onCheckedChange,
  disabled,
  showLabel = false,
}: {
  label: string;
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  disabled?: boolean;
  showLabel?: boolean;
}) {
  return (
    <button
      type="button"
      role="switch"
      className={showLabel ? "iris-labelled-switch" : "iris-switch"}
      aria-label={label}
      aria-checked={checked}
      disabled={disabled}
      onClick={() => onCheckedChange(!checked)}
    >
      {showLabel ? <><span className="iris-switch" aria-hidden="true" /><span>{label}</span></> : null}
    </button>
  );
}

/** A controlled, in-place disclosure that retains content while its height settles.
 * The host disables required form fields when closed and supplies its labelled trigger.
 */
export function Reveal({ open, children, id, className }: {
  open: boolean;
  children: ReactNode;
  id?: string;
  className?: string;
}) {
  return <div id={id} className={classes("iris-reveal", className)} data-open={open} inert={!open} aria-hidden={!open}>
    <div className="iris-reveal-inner">{children}</div>
  </div>;
}

/** Shared labels and help for host-supplied selects, textareas and structured controls. */
export function ControlField({label,htmlFor,hint,error,children}:{label:string;htmlFor:string;hint?:string;error?:string;children:ReactNode}) {
 return <div className="iris-control-field"><label className="iris-label" htmlFor={htmlFor}>{label}</label>{children}{hint||error?<p className="iris-help" id={`${htmlFor}-help`} role={error?'alert':undefined}>{error||hint}</p>:null}</div>;
}
