import { useMemo } from "react";
import { formatUntil, modelState, providerLabel, retryTime, sentenceCase } from "../format";
import { DataTable, type DataColumn } from "../iris/dashboard";
import { StatusLabel } from "../iris/patterns";
import { Dialog, useRetained } from "../iris/react";
import { accountLabel, type ModelRow } from "../model";
import { useConduit } from "../store";
import type { ModelAccountDecision } from "../types";

/** Why a model can or cannot run: one line per account, in burn order. */
export function ModelDialog() {
  const { data, modelId, openModel, models, cooldowns } = useConduit();
  const model = models.find((item) => item.id === modelId) ?? null;
  const shown = useRetained(model);
  const hold = shown && cooldowns.get(shown.id);
  return (
    <Dialog
      open={Boolean(model)}
      size="lg"
      title={shown?.id ?? "Model"}
      description={shown ? `${shown.provider ? providerLabel(shown.provider, data.pool.providerNames) : "Gateway"}. ${sentence(hold?.reason ?? shown.reason)}` : undefined}
      closeLabel="Close model"
      onClose={() => openModel(null)}
    >
      {shown ? <ModelDetail key={shown.id} model={shown} /> : null}
    </Dialog>
  );
}

const sentence = (text: string) => (text ? sentenceCase(text).replace(/\.?$/, ".") : "");

interface OrderedDecision extends ModelAccountDecision {
  order: number;
}

function ModelDetail({ model }: { model: ModelRow }) {
  const { data, now, openAccount, openModel, cooldowns } = useConduit();
  const hold = cooldowns.get(model.id);
  const state = modelState(model, hold);
  const decisions = useMemo<OrderedDecision[]>(
    () =>
      [...model.accounts]
        .sort((a, b) => b.priority - a.priority)
        .map((decision, index) => ({ ...decision, order: index + 1 })),
    [model.accounts],
  );

  const columns: DataColumn<OrderedDecision>[] = [
    { id: "order", label: "Order", render: (decision) => <span className="cd-order">{decision.order}</span> },
    {
      id: "account",
      label: "Account",
      render: (decision) => (
        <button
          type="button"
          className="cd-rowlink cd-nowrap"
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
      label: hold ? "Account eligibility" : "Can serve it",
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
      id: "reset",
      label: "Next reset",
      render: (decision) =>
        decision.resetsAt ? (
          <span className="cd-num cd-nowrap">{formatUntil(decision.resetsAt, now)}</span>
        ) : (
          <span className="cd-subtle cd-nowrap">Unknown</span>
        ),
    },
  ];

  return (
    <>
      <div className="cd-dialog-status">
        <StatusLabel word={state.word} tone={state.tone} />
        <span className="cd-subtle">
          {hold ? `Retry at ${retryTime(hold.until)}. The gateway has paused this model for all accounts.`
            : model.primaryAccount ? `Served by ${accountLabel(data, model.primaryAccount)}` : "No account is serving it"}
        </span>
      </div>
      <DataTable
        caption="Each account's decision for this model"
        columns={columns}
        rows={decisions}
        rowKey={(decision) => decision.account}
        responsive="stack"
        stackBelow={620}
        empty={model.provider ? "No account offers this model." : "No account information is available for this model."}
      />
    </>
  );
}
