import { useLayoutEffect, useState } from "react";
import { useConduit } from "../store";
import { draftConflict, editDraft, type Draft } from "./drafts";

export function useUnsavedChanges(dirty: boolean, saving: boolean) {
  const { setSettingsState } = useConduit();
  useLayoutEffect(() => {
    if (!dirty && !saving) return;
    setSettingsState(saving ? "saving" : "dirty");
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = true;
    };
    window.addEventListener("beforeunload", warn);
    return () => {
      window.removeEventListener("beforeunload", warn);
      setSettingsState("clean");
    };
  }, [dirty, saving, setSettingsState]);
}

export function useDraft<T>(saved: T, revision: string) {
  const [edit, setEdit] = useState<Draft<T> | null>(null);
  const [rejected, setRejected] = useState(false);
  return {
    draft: edit?.value ?? saved,
    base: edit?.base ?? saved,
    dirty: edit !== null,
    conflict: !!edit && (rejected || draftConflict(edit, saved, revision)),
    revision: edit?.revision ?? revision,
    change: (next: T) => {
      const updated = editDraft(edit, saved, revision, next);
      setEdit(updated);
      if (!updated) setRejected(false);
    },
    reject: () => setRejected(true),
    discard: () => {
      setEdit(null);
      setRejected(false);
    },
  };
}
