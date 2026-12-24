import { River } from "../components/River";
import { useConduit } from "../store";

/** Timeline: the coming week played forward, one river per provider. */
export function TimelineView() {
  const { ahead, pools, scope } = useConduit();
  return <River runs={pools.filter((pool) => !scope || pool.provider === scope).map((pool) => ahead.get(pool.provider)!)} />;
}
