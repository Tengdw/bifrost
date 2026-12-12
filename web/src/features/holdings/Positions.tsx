import { useEffect, useState } from "react";
import { positions, RequestError } from "../../api/snapshots";
import type { Account } from "../../api/snapshots";
import { useProviderAmountFormatters } from "../../shared/AmountFormattersContext";
import { accountLabel, scopeLabel } from "../../shared/accountScopes";
import { compareDecimal } from "../../shared/decimal";
import { PositionsView } from "./PositionsView";
import type { PositionDirection, PositionsViewState } from "./PositionsView";

const marginModes = new Map([
  ["cross", "全仓"],
  ["isolated", "逐仓"],
]);

export interface PositionCoverageGap {
  accountId: string;
  wallet: string;
  reason: string | null;
}

type PositionResult = Awaited<ReturnType<typeof positions>>;
type PositionRead =
  | { key: string; kind: "error" }
  | { key: string; kind: "ready"; data: PositionResult };

export function Positions({
  accountIds,
  accountNames,
  batchId,
  complete,
  unobservedScopes,
  uncollectedAccountIds,
  onUnauthorized,
}: {
  accountIds: string[];
  accountNames: Account[];
  batchId: string;
  complete: boolean;
  unobservedScopes: PositionCoverageGap[];
  uncollectedAccountIds: ReadonlySet<string>;
  onUnauthorized: () => void;
}) {
  const formats = useProviderAmountFormatters();
  const [direction, setDirection] = useState<PositionDirection>("all");
  const [attempt, setAttempt] = useState(0);
  const [read, setRead] = useState<PositionRead>();
  const accountKey = accountIds.join(",");
  const queryKey = [batchId, accountKey, attempt].join("/");

  useEffect(() => {
    const controller = new AbortController();
    positions(
      controller.signal,
      accountKey ? accountKey.split(",") : [],
      batchId,
    )
      .then((data) => {
        if (!controller.signal.aborted)
          setRead({ key: queryKey, kind: "ready", data });
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        if (error instanceof RequestError && error.status === 401) {
          onUnauthorized();
          return;
        }
        setRead({ key: queryKey, kind: "error" });
      });
    return () => controller.abort();
  }, [accountKey, batchId, queryKey, onUnauthorized]);

  let state: PositionsViewState = { kind: "loading" };
  if (read?.key === queryKey && read.kind === "error") {
    state = {
      kind: "error",
      message: "仓位读取失败",
      retry: () => setAttempt((previous) => previous + 1),
    };
  }
  if (read?.key === queryKey && read.kind === "ready") {
    const { items, coverage } = read.data;
    const accounts = new Map(
      accountNames.map((account) => [account.id, account]),
    );
    const renderAccount = (id: string) => {
      const account = accounts.get(id);
      return account ? accountLabel(account) : id;
    };
    const reportedScopes = new Set(
      coverage?.map(({ accountId, wallet }) => accountId + "/" + wallet),
    );
    const gaps = [
      ...(coverage ?? []).flatMap(
        ({ accountId, wallet, quality, reason, observedAt }) =>
          quality === "complete"
            ? []
            : [
                {
                  accountId,
                  wallet,
                  reason:
                    reason ||
                    (quality === "unavailable" && observedAt === null
                      ? "本批未观察仓位"
                      : "仓位明细不完整"),
                },
              ],
      ),
      ...unobservedScopes.filter(
        ({ accountId, wallet }) =>
          !reportedScopes.has(accountId + "/" + wallet),
      ),
    ];
    const problems = gaps.filter(
      ({ accountId }) => !uncollectedAccountIds.has(accountId),
    );
    const hasUncollected = uncollectedAccountIds.size > 0;
    const confirmed =
      problems.length === 0 &&
      !hasUncollected &&
      (coverage !== undefined || complete);

    state = {
      kind: "ready",
      empty: confirmed
        ? "没有合约仓位"
        : problems.length === 0 && hasUncollected
          ? "本批暂无可展示的合约仓位"
          : "本批未确认合约仓位，请核对钱包状态",
      notices: problems.map(({ accountId, wallet, reason }) => ({
        id: accountId + "/" + wallet,
        text: [
          renderAccount(accountId),
          scopeLabel(wallet),
          reason || "仓位明细不完整",
        ].join(" · "),
      })),
      rows: items.map((row) => {
        const provider =
          row.provider ??
          accounts.get(row.accountId)?.provider ??
          (row.wallet === "trading" || row.positionId ? "okx" : "binance");
        const format = formats(provider);
        const side = row.side.toLowerCase();
        return {
          id: [
            row.accountId,
            row.wallet,
            row.symbol,
            row.side,
            row.positionId,
          ].join("/"),
          account: renderAccount(row.accountId),
          symbol: row.symbol,
          side:
            side === "both"
              ? "net"
              : side === "long" || side === "short" || side === "net"
                ? side
                : row.side,
          mode: row.mode,
          marginMode:
            row.marginMode &&
            (marginModes.get(row.marginMode) ?? row.marginMode),
          quantity:
            provider === "binance"
              ? format.marketQuantity(row.quantity, row.symbol, "usdm")
              : format.positionQuantity(
                  row.quantity,
                  row.symbol,
                  row.quantityUnit,
                ),
          marginAsset: row.marginAsset,
          unrealized:
            row.unrealized === null
              ? null
              : format.assetAmount(row.unrealized, row.marginAsset),
          pnlSign:
            row.unrealized === null ? 0 : compareDecimal(row.unrealized, "0"),
          notional:
            row.notional === null
              ? null
              : provider === "okx"
                ? format.assetAmount(row.notional, "USD") + " USD"
                : format.marketQuoteAmount(row.notional, row.symbol, "usdm"),
        };
      }),
    };
  }
  return (
    <PositionsView
      state={state}
      direction={direction}
      onDirection={setDirection}
    />
  );
}
