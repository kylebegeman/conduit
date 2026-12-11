import { accountState, formatUntil, modelState, providerLabel, sentenceCase } from "../format";
import { DataTable, Dialog, StatusLabel, useRetained, type DataColumn } from "../iris/react";
import { accountLabel } from "../model";
import { useConduit } from "../store";
import type { ModelAccountDecision, ModelAvailability } from "../types";

/** Why a model can or cannot run: one line per account, in burn order. */
export function ModelDialog() {
  const { data, modelId, openModel } = useConduit();
  const model = data.availability.find((item) => item.id === modelId) ?? null;
  const shown = useRetained(model);
  return (
    <Dialog
      open={Boolean(model)}
      size="lg"
      title={shown?.id ?? "Model"}
      description={shown ? `${providerLabel(shown.provider)}. ${sentence(shown.reason)}` : undefined}
      closeLabel="Close model"
      onClose={() => openModel(null)}
    >
      {shown ? <ModelDetail model={shown} /> : null}
    </Dialog>
  );
}

const sentence = (text: string) => (text ? sentenceCase(text).replace(/\.?$/, ".") : "");

function ModelDetail({ model }: { model: ModelAvailability }) {
  const { data, now, openAccount, openModel } = useConduit();
  const state = modelState(model);
  const decisions = [...model.accounts].sort((a, b) => b.priority - a.priority);

  const columns: DataColumn<ModelAccountDecision>[] = [
    { id: "order", label: "Order", render: (decision) => <span className="cd-order">{decisions.indexOf(decision) + 1}</span> },
    {
      id: "account",
      label: "Account",
      render: (decision) => (
        <button
          type="button"
          className="cd-rowlink"
          onClick={() => {
            openModel(null);
            openAccount(decision.account);
          }}
        >
          {decision.displayName || accountLabel(data, decision.account)}
        </button>
      ),
    },
    {
      id: "decision",
      label: "Can serve it",
      render: (decision) => (
        <div className="cd-cellstack">
          <StatusLabel
            word={decision.eligible ? (decision.creditOnly ? "Yes, on credits" : "Yes") : "No"}
            tone={decision.eligible ? (decision.creditOnly ? "warn" : "ok") : "danger"}
          />
          <span className="cd-subtle">{sentenceCase(decision.explanation)}</span>
        </div>
      ),
    },
    {
      id: "state",
      label: "Account state",
      render: (decision) => accountState({ state: decision.state }).word,
    },
    {
      id: "reset",
      label: "Frees up",
      render: (decision) =>
        decision.resetsAt ? (
          <span className="cd-num">{formatUntil(decision.resetsAt, now)}</span>
        ) : (
          <span className="cd-subtle">{decision.eligible ? "Ready now" : "Unknown"}</span>
        ),
    },
  ];

  return (
    <>
      <div className="cd-dialog-status">
        <StatusLabel word={state.word} tone={state.tone} />
        <span className="cd-subtle">
          {model.primaryAccount ? `Served by ${accountLabel(data, model.primaryAccount)}` : "No account is serving it"}
        </span>
      </div>
      <DataTable
        caption="Each account's decision for this model"
        columns={columns}
        rows={decisions}
        rowKey={(decision) => decision.account}
        responsive="stack"
        stackBelow={620}
        empty="No account offers this model."
      />
    </>
  );
}
