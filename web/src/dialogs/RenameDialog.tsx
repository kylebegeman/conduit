import { useId, useState } from "react";
import type { NameTarget } from "../api";
import { providerLabel } from "../format";
import { Button, Dialog, Field } from "../iris/react";
import { useConduit } from "../store";

/** The target stays an ID for the entire edit, even if another label matches it. */
export function RenameDialog({ target, displayName = "", close }: {
  target: NameTarget;
  displayName?: string;
  close: () => void;
}) {
  const { rename } = useConduit();
  const form = useId();
  const [open, setOpen] = useState(true);
  const [original] = useState(displayName);
  const [draft, setDraft] = useState(original);
  const [saving, setSaving] = useState(false);
  const [failure, setFailure] = useState("");
  const provider = "provider" in target;
  const clean = draft.trim();
  const error = !saving && original !== displayName ? "The name changed elsewhere. Close and reopen to edit the new name."
    : /[\p{Cc}\p{Cf}]/u.test(draft) ? "Remove control or invisible formatting characters."
    : [...clean].length > 60 ? "Use 60 characters or fewer." : "";
  const unchanged = clean === original;

  async function save() {
    if (saving || error || unchanged) return;
    setSaving(true);
    setFailure("");
    try {
      await rename(target, clean);
      setOpen(false);
    } catch (cause) {
      setFailure(cause instanceof Error ? cause.message : "Could not save the name. Try again.");
      setSaving(false);
    }
  }

  return (
    <Dialog
      size="sm"
      open={open}
      title={provider ? "Rename provider" : "Rename account"}
      description={provider ? `The provider ID stays ${target.provider}.` : `The account ID stays ${target.account}.`}
      closeLabel="Close name editor"
      onClose={() => { if (!saving) setOpen(false); }}
      onAfterClose={close}
      footer={
        <>
          <Button disabled={saving} onClick={() => setOpen(false)}>Cancel</Button>
          <Button type="submit" form={form} variant="primary" pending={saving} pendingLabel="Saving" disabled={!!error || unchanged}>
            {clean || !original ? "Save name" : "Reset name"}
          </Button>
        </>
      }
    >
      <form id={form} className="cd-name-form" autoComplete="off" onSubmit={(event) => {
        event.preventDefault();
        void save();
      }}>
        <Field
          label="Display name" autoFocus value={draft} disabled={saving}
          placeholder={provider ? providerLabel(target.provider) : target.account.replace(/\.json$/, "")}
          hint="Up to 60 characters. Leave blank to use the original name."
          error={error || failure}
          onFocus={(event) => event.currentTarget.select()}
          onChange={(event) => { setDraft(event.target.value); setFailure(""); }}
        />
      </form>
    </Dialog>
  );
}
