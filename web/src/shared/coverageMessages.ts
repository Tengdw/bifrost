import { scopeLabel } from "./accountScopes";

export interface CoverageAccount {
  alias: string;
  provider: string;
}

const accountIdPattern = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i;
const uncollected = "本批未采集";
const partialEarn = "earn 已采集，部分资产待核对";

export function coverageMessages(
  reasons: string[],
  accounts: ReadonlyMap<string, CoverageAccount>,
  group = false,
) {
  const notices: string[] = [];
  const diagnostics: string[] = [];
  const uncollectedAccountIds = new Set<string>();
  const partialEarnAccounts = new Set(
    reasons
      .filter((reason) => reason.endsWith(" " + partialEarn))
      .map((reason) => reason.slice(0, -partialEarn.length - 1)),
  );

  for (const reason of new Set(reasons)) {
    const separator = reason.indexOf(" ");
    const id = reason.slice(0, separator);
    const account = accounts.get(id);
    if (separator < 0 || (!account && !accountIdPattern.test(id))) {
      notices.push(reason);
      continue;
    }

    const alias = account?.alias.trim();
    const sameAlias = alias
      ? [...accounts].filter(
          ([otherId, other]) => otherId !== id && other.alias.trim() === alias,
        )
      : [];
    const suffix = id.slice(-8);
    const label = !alias
      ? `名称未识别（ID ${id}）`
      : sameAlias.length === 0
        ? alias
        : `${alias}（${sameAlias.some(([otherId]) => otherId.endsWith(suffix)) ? id : suffix}）`;
    const message = reason.slice(separator + 1);
    if (message === uncollected) {
      if (!group) notices.push(`${label} ${message}`);
      else if (uncollectedAccountIds.size === 0) notices.push("部分覆盖");
      uncollectedAccountIds.add(id);
      continue;
    }

    const scopeEnd = message.indexOf(" ");
    const scope = message.slice(0, scopeEnd);
    const okxEarn =
      scope === "earn" &&
      (account?.provider === "okx" || partialEarnAccounts.has(id));
    const text =
      scopeEnd < 0
        ? `${label} ${message}`
        : `${label} · ${okxEarn ? "OKX 赚币" : scopeLabel(scope)} ${message.slice(scopeEnd + 1)}`;
    if (okxEarn && partialEarnAccounts.has(id) && message !== partialEarn) {
      diagnostics.push(text);
    } else {
      notices.push(text);
    }
  }

  return {
    notices,
    diagnostics,
    uncollectedAccountIds,
    hasObservedPartialEarn: partialEarnAccounts.size > 0,
  };
}
