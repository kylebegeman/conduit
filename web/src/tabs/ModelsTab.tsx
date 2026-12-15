import { useMemo, useState } from "react";
import { ProviderDisc } from "../components/Identity";
import { RowLine, RowList, useNarrow } from "../components/RowList";
import { PROVIDER_ORDER, formatUntil, modelState, plural, providerKeywords, providerLabel } from "../format";
import { DataTable, type DataColumn } from "../iris/dashboard";
import { SearchField, StatusLabel } from "../iris/patterns";
import { EmptyState, Icon } from "../iris/react";
import { accountLabel } from "../model";
import { useConduit } from "../store";
import type { ModelAvailability } from "../types";

/** What can run right now, and which account will serve it. */
export function ModelsTab() {
  const { data, scope, now, openModel } = useConduit();
  const [query, setQuery] = useState("");
  const narrow = useNarrow();

  const rows = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return data.availability
      .filter((model) => !scope || model.provider === scope)
      .filter((model) => !needle || [model.id, ...providerKeywords(model.provider, data.pool.providerNames)]
        .some((value) => value.toLowerCase().includes(needle)))
      .sort(
        (a, b) =>
          PROVIDER_ORDER.indexOf(a.provider) - PROVIDER_ORDER.indexOf(b.provider) || a.id.localeCompare(b.id),
      );
  }, [data.availability, data.pool.providerNames, scope, query]);

  const blocked = rows.filter((model) => model.state === "unavailable").length;

  const columns: DataColumn<ModelAvailability>[] = [
    {
      id: "model",
      label: "Model",
      render: (model) => (
        <button type="button" className="cd-rowlink cd-code" onClick={() => openModel(model.id)}>
          {model.id}
        </button>
      ),
    },
    {
      id: "provider",
      label: "Provider",
      render: (model) => (
        <span className="cd-who">
          <ProviderDisc provider={model.provider} size="sm" />
          {providerLabel(model.provider, data.pool.providerNames)}
        </span>
      ),
    },
    {
      id: "state",
      label: "State",
      render: (model) => {
        const state = modelState(model);
        return <StatusLabel word={state.word} tone={state.tone} />;
      },
    },
    {
      id: "serving",
      label: "Served by",
      render: (model) =>
        model.primaryAccount ? accountLabel(data, model.primaryAccount) : <span className="cd-subtle">No account</span>,
    },
    {
      id: "backups",
      label: "Backups",
      numeric: true,
      render: (model) => {
        const poolCount = model.eligibleCount > 0 ? model.eligibleCount : model.creditCount;
        const backups = Math.max(0, poolCount - (model.primaryAccount ? 1 : 0));
        return backups ? backups : <span className="cd-subtle">None</span>;
      },
    },
    {
      id: "reset",
      label: "Next reset",
      render: (model) =>
        model.nextResetAt ? (
          <span className="cd-num">{formatUntil(model.nextResetAt, now)}</span>
        ) : (
          <span className="cd-subtle">Unknown</span>
        ),
    },
  ];

  const empty = (
    <EmptyState icon={<Icon name="layers" size={22} />} title={query ? "No model matches" : "No models yet"} heading="h3">
      {query ? `Nothing here contains "${query}".` : "Models appear once an account is connected and read."}
    </EmptyState>
  );

  return (
    <div className="cd-panel">
      <div className="cd-panel-head">
        <p>
          {plural(rows.length, "model")}
          {blocked ? `, ${blocked} unavailable` : ""}. Choose a model to see why each account can or cannot serve it.
        </p>
        <div className="cd-panel-tools">
          <SearchField
            label="Filter models"
            placeholder="Filter models"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            onClear={() => setQuery("")}
          />
        </div>
      </div>
      {narrow ? (
        <RowList label="Models and the accounts serving them" rows={rows} rowKey={(model) => model.id} empty={empty}>
          {(model) => {
            const state = modelState(model);
            const poolCount = model.eligibleCount > 0 ? model.eligibleCount : model.creditCount;
            const backups = Math.max(0, poolCount - (model.primaryAccount ? 1 : 0));
            return (
              <>
                <RowLine
                  start={
                    <button type="button" className="cd-rowlink cd-code" onClick={() => openModel(model.id)}>
                      {model.id}
                    </button>
                  }
                  end={<StatusLabel word={state.word} tone={state.tone} />}
                />
                <RowLine
                  start={
                    <span className="cd-subtle">
                      {model.primaryAccount ? `Served by ${accountLabel(data, model.primaryAccount)}` : "No account"}
                      {backups ? `, ${plural(backups, "backup")}` : ""}
                    </span>
                  }
                />
              </>
            );
          }}
        </RowList>
      ) : (
        <DataTable
          caption="Models and the accounts serving them"
          columns={columns}
          rows={rows}
          rowKey={(model) => model.id}
          empty={empty}
        />
      )}
    </div>
  );
}
