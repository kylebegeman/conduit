import { useMemo, useState } from "react";
import { ProviderDisc } from "../components/Identity";
import { RowLine, RowList, useNarrow } from "../components/RowList";
import { PROVIDER_ORDER, formatUntil, modelState, plural, providerKeywords, providerLabel, retryTime } from "../format";
import { DataTable, type DataColumn } from "../iris/dashboard";
import { SearchField, StatusLabel } from "../iris/patterns";
import { EmptyState, Icon } from "../iris/react";
import { accountLabel, gatewayOnly, type ModelRow } from "../model";
import { useConduit } from "../store";

/** What can run right now, and which account will serve it. */
export function ModelsTab() {
  const { data, scope, now, openModel, models, cooldowns } = useConduit();
  const [query, setQuery] = useState("");
  const narrow = useNarrow();

  const rows = useMemo(() => {
    const needle = query.trim().toLowerCase();
    const order = ({ provider }: ModelRow) => provider ? PROVIDER_ORDER.indexOf(provider) : PROVIDER_ORDER.length;
    return models
      .filter((model) => !scope || model.provider === scope)
      .filter((model) => {
        if (!needle) return true;
        const state = modelState(model, cooldowns.get(model.id));
        const labels = model.provider ? providerKeywords(model.provider, data.pool.providerNames) : [];
        return [model.id, state.word, ...labels].some((value) => value.toLowerCase().includes(needle));
      })
      .sort((a, b) => order(a) - order(b) || a.id.localeCompare(b.id));
  }, [models, data.pool.providerNames, scope, query, cooldowns]);

  const cooling = rows.filter((model) => cooldowns.has(model.id)).length;
  const blocked = rows.filter((model) => model.state === "unavailable" && !cooldowns.has(model.id)).length;
  const serving = (model: ModelRow) => {
    const hold = cooldowns.get(model.id);
    if (hold) return `Retry at ${retryTime(hold.until)}`;
    return model.primaryAccount ? accountLabel(data, model.primaryAccount) : "No account";
  };

  const columns: DataColumn<ModelRow>[] = [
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
      render: (model) => model.provider ? (
        <span className="cd-who">
          <ProviderDisc provider={model.provider} size="sm" />
          {providerLabel(model.provider, data.pool.providerNames)}
        </span>
      ) : <span className="cd-subtle">Unknown</span>,
    },
    {
      id: "state",
      label: "State",
      render: (model) => {
        const state = modelState(model, cooldowns.get(model.id));
        return <StatusLabel word={state.word} tone={state.tone} />;
      },
    },
    {
      id: "serving",
      label: cooling ? "Account or retry time" : "Served by",
      render: (model) =>
        <span className={cooldowns.has(model.id) || !model.primaryAccount ? "cd-subtle" : undefined}>{serving(model)}</span>,
    },
    {
      id: "backups",
      label: "Backups",
      numeric: true,
      render: (model) => {
        if (cooldowns.has(model.id)) return <span className="cd-subtle">On hold</span>;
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

  const direct = gatewayOnly(data);
  const empty = (
    <EmptyState icon={<Icon name="layers" size={22} />} title={query ? "No model matches" : direct ? "No active cooldowns" : "No models yet"} heading="h3">
      {query ? `Nothing here contains "${query}".` : direct
        ? "Models appear here while they cool down. Check Traffic for recent requests."
        : "Models appear once an account is connected and read."}
    </EmptyState>
  );

  return (
    <div className="cd-panel">
      {(!direct || models.length > 0 || query) && (
        <div className="cd-panel-head">
          {direct ? (
            <p>Choose a model to see why it is cooling down.</p>
          ) : (
            <p>
              {plural(rows.length, "model")}
              {cooling ? `, ${cooling} cooling down` : ""}
              {blocked ? `, ${blocked} unavailable` : ""}. Choose a model to see why each account can or cannot serve it.
            </p>
          )}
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
      )}
      {narrow ? (
        <RowList label="Models and the accounts serving them" rows={rows} rowKey={(model) => model.id} empty={empty}>
          {(model) => {
            const state = modelState(model, cooldowns.get(model.id));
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
                      {model.primaryAccount && !cooldowns.has(model.id) ? "Served by " : ""}{serving(model)}
                      {backups && !cooldowns.has(model.id) ? `, ${plural(backups, "backup")}` : ""}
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
