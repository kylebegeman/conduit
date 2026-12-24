import { useEffect, useId, useState } from "react";
import type { NameTarget } from "../api";
import { providerLabel } from "../format";
import { Button, Field } from "../iris/react";
import { useConduitData } from "../store";

/** Renames a provider or an account where it stands. The target stays an ID for the whole edit. */
export function NameForm({ target, displayName = "", close }: { target: NameTarget; displayName?: string; close: () => void }) {
  const { rename } = useConduitData();
  const form = useId();
  const [original] = useState(displayName);
  const [draft, setDraft] = useState(original);
  const [saving, setSaving] = useState(false);
  const [failure, setFailure] = useState("");
  // The field takes focus as soon as it is there. Whatever had it before gets it back.
  const [opener] = useState(() => document.activeElement);
  useEffect(() => () => { if (document.activeElement === document.body && opener instanceof HTMLElement) opener.focus(); }, [opener]);
  const clean = draft.trim();
  const error = !saving && original !== displayName ? "The name changed elsewhere. Cancel and open it again."
    : /[\p{Cc}\p{Cf}]/u.test(draft) ? "Remove control or invisible formatting characters."
    : [...clean].length > 60 ? "Use 60 characters or fewer." : "";
  const save = async () => {
    if (saving || error) return;
    if (clean === original) return close();
    setSaving(true);
    try {
      await rename(target, clean);
      close();
    } catch (cause) {
      setFailure(cause instanceof Error ? cause.message : "Could not save the name. Try again.");
      setSaving(false);
    }
  };
  return (
    <form
      id={form} className="cd-name-edit" autoComplete="off" onSubmit={(event) => { event.preventDefault(); void save(); }}
      onKeyDown={(event) => { if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); if (!saving) close(); } }}
    >
      <Field
        label="Display name" autoFocus value={draft} readOnly={saving}
        placeholder={"provider" in target ? providerLabel(target.provider) : target.account.replace(/\.json$/, "")}
        hint="Up to 60 characters. Leave blank for the original name." error={error || failure}
        onFocus={(event) => event.currentTarget.select()}
        onChange={(event) => { setDraft(event.target.value); setFailure(""); }}
      />
      <div>
        <Button type="submit" variant="primary" pending={saving} pendingLabel="Saving" disabled={!!error}>{clean || !original ? "Save name" : "Reset name"}</Button>
        <Button variant="outline" disabled={saving} onClick={close}>Cancel</Button>
      </div>
    </form>
  );
}
