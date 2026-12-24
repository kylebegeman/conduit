import { providerLabel } from "../format";
import { Icon } from "../iris/react";
import { useConduit } from "../store";

/** Says that the page is narrowed to one provider, and leads back out. The choice follows the reader from page to page, and so does this. */
export function ScopeChip() {
  const { data, scope, setScope } = useConduit();
  if (!scope) return null;
  return (
    <span className="cd-scope"><span>Only {providerLabel(scope, data.pool.providerNames)}</span>
      <button type="button" aria-label="Show every provider" onClick={() => setScope(null)}><Icon name="x" size={14} /></button></span>
  );
}
