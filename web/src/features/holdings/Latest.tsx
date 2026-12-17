import { percent } from "../dashboard/format";
import { displayTime } from "../../shared/displayTime";
import { compareDecimal } from "../../shared/decimal";
import { Positions } from "./Positions";
import { useEffect, useState } from "react";
import type { ComponentProps, ReactNode } from "react";
import { CollectionLayout, CollectionTable } from "./CollectionLayout";
import {
  HoldingsSummary,
  HoldingsDistribution,
  HoldingsTable,
  snapshotStateLabel,
} from "./HoldingsView";
import type { DistributionMode } from "./HoldingsView";
import { Panel } from "../../shared/ui/components";
import { Alert, Button } from "antd";
import { latest, RequestError } from "../../api/snapshots";
import type { Account } from "../../api/snapshots";
import { useProviderAmountFormatters } from "../../shared/AmountFormattersContext";
import {
  MASKED_AMOUNT,
  maskDiagnostic,
  useAmountsHidden,
} from "../../shared/amountPrivacy";
import {
  accountLabel,
  orderedScopes,
  scopeLabel,
} from "../../shared/accountScopes";
import {
  assetClassLabel,
  equityFallbackLabels,
  equitySessionLabels,
  quantityUnitLabel,
} from "../../shared/assetLabels";
import { coverageMessages } from "../../shared/coverageMessages";

function holdingScopeLabel(scope: string) {
  switch (scope) {
    case "spot":
    case "funding":
    case "earn":
      return scopeLabel(scope) + "钱包";
    default:
      return scopeLabel(scope);
  }
}
const balanceComponents = new Set([
  "free",
  "locked",
  "freeze",
  "withdrawing",
  "collateralAmount",
  "redeemingAmt",
  "bal",
  "availBal",
  "frozenBal",
  "eq",
  "cashBal",
  "isoEq",
  "upl",
  "liab",
  "autoLendMtAmt",
  "amt",
  "loanAmt",
  "pendingAmt",
  "earnings",
]);
const publicComponents = new Set([
  "mode",
  "product",
  "status",
  "earnShadowAsset",
  "autoLendStatus",
  "principalSource",
]);
const priceFailureLabels: Record<string, string> = {
  no_eligible_market_quote: "缺少有效行情",
  no_eligible_usd_conversion: "缺少美元折算汇率",
  no_eligible_equity_quote: "缺少有效美股行情",
  price_source_failed: "行情请求失败",
  price_source_timeout: "行情请求超时",
  price_source_permission_denied: "行情权限不足",
  equity_session_unverified: "无法核实行情时段",
  equity_session_no_trades: "本时段尚无成交",
  price_write_failed: "行情保存失败",
};
const positionScopes = new Set(["usdm", "trading"]);
function displayEquitySymbols(text: string) {
  return text
    .replace(/\bEQ_SKHYV\b/g, "SKHY")
    .replace(/\bEQ_(?=[A-Z0-9])/g, "");
}
function compareUsdDescending(left: string | null, right: string | null) {
  if (left === right) return 0;
  if (left === null) return 1;
  if (right === null) return -1;

  return compareDecimal(right, left);
}
type State =
  | { kind: "loading" | "running" | "error" | "empty" }
  | { kind: "ready"; data: Awaited<ReturnType<typeof latest>> };
export function Latest({
  accountIds = [],
  revision = 0,
  tab,
  tabs,
  onTabClick,
  controls,
  diagnostics,
  priceDetails,
  replay,
  replayReturn,
  onUnauthorized,
  accountNames = [],
  onBatchChange,
}: {
  accountIds?: string[] | null;
  revision?: number;
  tab: ComponentProps<typeof CollectionLayout>["activeTab"];
  tabs: ComponentProps<typeof CollectionLayout>["tabs"];
  onTabClick: ComponentProps<typeof CollectionLayout>["onLinkClick"];
  controls?: ReactNode;
  diagnostics?: ReactNode;
  priceDetails?: ReactNode;
  replay?: ReactNode;
  replayReturn?: ReactNode;
  onUnauthorized: () => void;
  accountNames?: Account[];
  onBatchChange?: (batchId: string | null) => void;
}) {
  const [state, setState] = useState<State>({ kind: "loading" });
  const [attempt, retry] = useState(0);
  const [mode, setMode] = useState<DistributionMode>("wallet");
  const [filters, setFilters] = useState<{
    wallet?: string;
    assetClass?: string;
  }>({});

  const accountKey = accountIds?.join(",") ?? null;
  const queryKey = JSON.stringify([accountKey, revision, attempt]);
  const [responseKey, setResponseKey] = useState(queryKey);
  useEffect(() => {
    if (accountIds === null) {
      onBatchChange?.(null);
      return;
    }
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    setResponseKey(queryKey);
    setState({ kind: "loading" });
    onBatchChange?.(null);
    latest(controller.signal, accountIds)
      .then((data) => {
        if (!controller.signal.aborted) {
          setState({ kind: "ready", data });
          onBatchChange?.(data.overview.batchId);
        }
      })
      .catch((e: unknown) => {
        if (
          !controller.signal.aborted &&
          e instanceof RequestError &&
          e.code === "batch_running"
        ) {
          setState({ kind: "running" });
          timer = setTimeout(() => retry((n) => n + 1), 1000);
          return;
        }
        if (!controller.signal.aborted) {
          if (e instanceof RequestError && e.status === 401) {
            onUnauthorized();
            return;
          }
          setState({
            kind:
              e instanceof RequestError && e.missingSnapshot
                ? "empty"
                : "error",
          });
        }
      });
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [queryKey, onBatchChange, onUnauthorized]);
  const current: State = responseKey === queryKey ? state : { kind: "loading" };
  const observedAt =
    current.kind === "ready" ? current.data.overview.observedAt : null;
  const layout = (children: ReactNode) => (
    <CollectionLayout
      observation={
        observedAt ? (
          <>
            北京时间{" "}
            <time dateTime={observedAt}>{displayTime(observedAt)}</time>
          </>
        ) : (
          "—"
        )
      }
      tabs={tabs}
      activeTab={tab}
      controls={controls}
      replayReturn={replayReturn}
      onLinkClick={onTabClick}
    >
      {diagnostics}
      {children}
    </CollectionLayout>
  );
  if (tab === "replay") return layout(replay);
  if (tab === "prices") return layout(priceDetails);
  if (accountIds === null)
    return layout(
      <Panel padded className="collection-state" aria-live="polite">
        <p>请选择可用账号以读取同批持仓。</p>
      </Panel>,
    );
  if (current.kind !== "ready")
    return layout(
      <Panel padded className="collection-state" aria-live="polite">
        <p>
          {current.kind === "running"
            ? "正在采集，结束后自动读取…"
            : current.kind === "loading"
              ? "正在读取同批持仓…"
              : current.kind === "empty"
                ? "暂无已采集批次"
                : "读取失败，请重试。"}
        </p>
        {current.kind !== "loading" && current.kind !== "running" && (
          <Button onClick={() => retry((n) => n + 1)}>重新读取</Button>
        )}
      </Panel>,
    );
  const { overview } = current.data;
  const accountMap = new Map(
    accountNames.map((account) => [account.id, account]),
  );
  const { uncollectedAccountIds, notices } = coverageMessages(
    overview.coverage.reasons,
    accountMap,
  );
  const unobservedScopes = overview.accountRows.flatMap(
    ({ accountId, wallets }) =>
      wallets.flatMap(({ wallet, coverage }) =>
        positionScopes.has(wallet) &&
        coverage.reasons.includes(wallet + " 未观察")
          ? [{ accountId, wallet, reason: wallet + " 未观察" }]
          : [],
      ),
  );
  return layout(
    <>
      <div className="collection-holdings-content" hidden={tab !== "holdings"}>
        <HoldingsDetails
          data={current.data}
          accountNames={accountNames}
          mode={mode}
          onMode={setMode}
          filters={filters}
          onFilters={setFilters}
        />
      </div>
      {tab === "positions" && (
        <>
          {uncollectedAccountIds.size > 0 && (
            <CollectionNotices notices={notices} />
          )}
          <Positions
            accountIds={accountIds}
            accountNames={accountNames}
            batchId={overview.batchId}
            complete={overview.coverage.quality === "complete"}
            unobservedScopes={unobservedScopes}
            uncollectedAccountIds={uncollectedAccountIds}
            onUnauthorized={onUnauthorized}
          />
        </>
      )}
    </>,
  );
}

function CollectionNotices({ notices }: { notices: string[] }) {
  const hidden = useAmountsHidden();
  return (
    <Alert
      type="warning"
      message={displayEquitySymbols(
        (hidden ? notices.map(maskDiagnostic) : notices).join("；"),
      )}
    />
  );
}

function HoldingsDetails({
  data,
  accountNames,
  mode,
  onMode,
  filters,
  onFilters,
}: {
  data: Awaited<ReturnType<typeof latest>>;
  accountNames: Account[];
  mode: DistributionMode;
  onMode: (mode: DistributionMode) => void;
  filters: { wallet?: string; assetClass?: string };
  onFilters: (filters: { wallet?: string; assetClass?: string }) => void;
}) {
  const amountsHidden = useAmountsHidden();
  const formats = useProviderAmountFormatters();
  const { assetAmount } = formats();
  const usdAmount = (value: string | null | undefined) =>
    amountsHidden && value != null ? MASKED_AMOUNT : assetAmount(value, "USD");
  const usdPrice = (value: string) => assetAmount(value, "USD");
  const diagnosticText = (reasons: string[]) =>
    displayEquitySymbols(
      (amountsHidden ? reasons.map(maskDiagnostic) : reasons).join("；"),
    );
  const { wallet: holdingScope, assetClass: holdingClass } = filters;
  const { overview: o } = data;
  const accounts = new Map(
    accountNames.map((account) => [account.id, account]),
  );
  const {
    notices,
    diagnostics,
    hasObservedPartialEarn,
    uncollectedAccountIds,
  } = coverageMessages(o.coverage.reasons, accounts);
  const providers = new Map(
    o.accountRows.map((row) => [row.accountId, row.provider]),
  );
  const providerOf = (id: string, provider?: string, wallet?: string) =>
    provider ||
    providers.get(id) ||
    accounts.get(id)?.provider ||
    (wallet === "trading" ? "okx" : undefined);
  const items = data.items.filter(
    (row) =>
      providerOf(row.accountId, row.provider, row.wallet) !== "okx" ||
      row.quantitySnapshot !== undefined ||
      row.quantity === null ||
      compareDecimal(row.quantity, "0") !== 0,
  );
  const wallets = mode === "wallet";
  const groups = wallets
    ? o.allocation.map((g) => ({ ...g, key: g.wallet }))
    : o.assetClassAllocation.map((g) => ({ ...g, key: g.assetClass }));
  const holdingScopes = orderedScopes([
    ...o.allocation.map(({ wallet }) => wallet),
    ...items.map(({ wallet }) => wallet),
    ...data.quantitySnapshots.map(({ wallet }) => wallet),
  ]);
  const holdingClasses = new Set([
    ...o.assetClassAllocation.map(({ assetClass }) => assetClass),
    ...items.map(({ assetClass }) => assetClass),
  ]);
  const visibleScope =
    holdingScope && holdingScopes.includes(holdingScope)
      ? holdingScope
      : undefined;
  const visibleClass =
    holdingClass && holdingClasses.has(holdingClass) ? holdingClass : undefined;
  const visibleItems = items.filter(
    ({ wallet, assetClass }) =>
      (!visibleScope || wallet === visibleScope) &&
      (!visibleClass || assetClass === visibleClass),
  );
  const visibleCoverage = [
    ...(visibleScope
      ? [o.allocation.find(({ wallet }) => wallet === visibleScope)?.coverage]
      : []),
    ...(visibleClass
      ? [
          o.assetClassAllocation.find(
            ({ assetClass }) => assetClass === visibleClass,
          )?.coverage,
        ]
      : []),
  ];
  const quantityIssues = data.quantitySnapshots.filter(
    ({ wallet, state, accountId }) =>
      state !== "succeeded" &&
      !uncollectedAccountIds.has(accountId) &&
      (!visibleScope || visibleScope === wallet),
  );
  const confirmedEmpty =
    quantityIssues.length === 0 &&
    (visibleCoverage.length ? visibleCoverage : [o.coverage]).every(
      (coverage) => coverage?.quality === "complete",
    );

  const observedRows = o.accountRows.filter(
    ({ accountId }) => !uncollectedAccountIds.has(accountId),
  );
  const scopes = observedRows.flatMap(({ wallets }) => wallets);
  const completeCount = scopes.filter(
    ({ coverage }) => coverage.quality === "complete",
  ).length;
  const statusSummary = uncollectedAccountIds.size
    ? `${observedRows.length + uncollectedAccountIds.size} 个账号 · ${uncollectedAccountIds.size} 个本批未采集`
    : `${observedRows.length} 个账号 · ${completeCount} / ${scopes.length} 项估值完整`;

  const renderAccount = (id: string) => {
    const account = accounts.get(id);
    return <span title={id}>{account ? accountLabel(account) : id}</span>;
  };
  const holdingFormats = (id: string, provider?: string, wallet?: string) =>
    formats(providerOf(id, provider, wallet));
  function quantityText(
    id: string,
    wallet: string,
    asset: string,
    quantity: string | null,
    provider?: string,
  ) {
    if (quantity === null) return "—";
    if (amountsHidden) return MASKED_AMOUNT;
    const source = providerOf(id, provider, wallet);
    const f = formats(source);
    return source === "okx"
      ? f.holdingQuantity(quantity, asset)
      : f.assetAmount(quantity, asset);
  }

  return (
    <>
      <HoldingsSummary
        key={o.batchId}
        statusSummary={statusSummary}
        notice={
          notices.length > 0 && (
            <Alert type="warning" message={diagnosticText(notices)} />
          )
        }
        complete={o.totalUsd !== null}
        total={usdAmount(o.totalUsd)}
        subtotal={usdAmount(o.pricedSubtotalUsd)}
        reason={
          o.totalUsd === null
            ? "本批存在未观察或待核对的资产"
            : "涵盖所选账号的全部钱包"
        }
        status={
          <>
            <p>
              {o.observedAt
                ? "已有本批观察"
                : hasObservedPartialEarn
                  ? "已采集，部分资产待核对"
                  : "暂无成功观察"}
            </p>
            {observedRows.map(({ accountId, wallets }) => (
              <div className="collection-status-item" key={accountId}>
                <strong>{renderAccount(accountId)}</strong>
                <p>
                  {wallets
                    .map(
                      ({ wallet, coverage }) =>
                        `${holdingScopeLabel(wallet)} · ${coverage.quality === "complete" ? "估值完整" : coverage.reasons.includes(wallet + " 未观察") ? "未观察" : "待核对"}`,
                    )
                    .join("；")}
                </p>
              </div>
            ))}
            {diagnostics.length > 0 && (
              <details>
                <summary>采集诊断</summary>
                <div>{diagnosticText(diagnostics)}</div>
              </details>
            )}
          </>
        }
      />
      <HoldingsDistribution
        mode={mode}
        onMode={onMode}
        chartAmount={usdAmount(o.pricedSubtotalUsd)}
        chartNote={
          o.totalUsd === null
            ? "本批完整总额未知，完整权益占比留空。"
            : "占比按本批完整总额计算。"
        }
        groups={groups.map((group) => ({
          key: group.key,
          label: wallets
            ? holdingScopeLabel(group.key)
            : assetClassLabel(group.key),
          total: group.valueUsd === null ? null : usdAmount(group.valueUsd),
          subtotal: usdAmount(group.pricedSubtotalUsd),
          zero:
            !amountsHidden &&
            group.valueUsd !== null &&
            compareDecimal(group.valueUsd, "0") === 0,
          share: group.share,
          shareText: percent(group.share, 1, false),
          note:
            diagnosticText(
              coverageMessages(group.coverage.reasons, accounts, true).notices,
            ) ||
            (group.coverage.quality === "complete" ? undefined : "部分覆盖"),
        }))}
      />
      <HoldingsTable
        sorted
        targetAt={data.targetAt}
        notices={
          quantityIssues.length > 0 &&
          quantityIssues.map((issue) => (
            <p key={issue.accountId + "/" + issue.wallet}>
              {renderAccount(issue.accountId)} ·{" "}
              {holdingScopeLabel(issue.wallet)} · 数量快照
              {snapshotStateLabel(issue.state)}
            </p>
          ))
        }
        empty={
          confirmedEmpty
            ? "已确认空仓"
            : "本批持仓未观察或不完整，请查看缺失原因"
        }
        filters={
          <>
            {holdingScopes.length > 0 && (
              <select
                aria-label="持仓钱包"
                value={visibleScope ?? ""}
                onChange={(event) =>
                  onFilters({ ...filters, wallet: event.target.value })
                }
              >
                <option value="">全部钱包</option>
                {holdingScopes.map((value) => (
                  <option key={value} value={value}>
                    {holdingScopeLabel(value)}
                  </option>
                ))}
              </select>
            )}
            {holdingClasses.size > 0 && (
              <select
                aria-label="持仓类别"
                value={visibleClass ?? ""}
                onChange={(event) =>
                  onFilters({ ...filters, assetClass: event.target.value })
                }
              >
                <option value="">全部类别</option>
                {Array.from(holdingClasses, (value) => (
                  <option key={value} value={value}>
                    {assetClassLabel(value)}
                  </option>
                ))}
              </select>
            )}
          </>
        }
        rows={[...visibleItems]
          .sort((left, right) =>
            compareUsdDescending(left.valueUsd, right.valueUsd),
          )
          .map((row) => ({
            key: [row.accountId, row.wallet, row.itemKey].join("/"),
            symbol: [
              displayEquitySymbols(row.underlyingSymbol || row.asset),
              row.market,
            ]
              .filter(Boolean)
              .join(" · "),
            wallet: holdingScopeLabel(row.wallet),
            account: renderAccount(row.accountId),
            quantity: [
              quantityText(
                row.accountId,
                row.wallet,
                row.asset,
                row.quantity,
                row.provider,
              ),
              row.quantity !== null && quantityUnitLabel(row.quantityUnit),
            ]
              .filter(Boolean)
              .join(" "),
            value: usdAmount(row.valueUsd),
            quantityState:
              row.quantitySnapshot?.state ??
              (row.observedAt ? "succeeded" : "unknown"),
            priceState:
              row.priceSnapshot?.state ?? (row.price ? "succeeded" : "unknown"),
            evidence: (
              <dl className="bf-holding-evidence">
                <div>
                  <dt>账号标识</dt>
                  <dd>{row.accountId}</dd>
                </div>
                <div>
                  <dt>观察时间</dt>
                  <dd>{displayTime(row.observedAt)}</dd>
                </div>
                <div>
                  <dt>账户模式</dt>
                  <dd>{row.mode || row.components?.mode || "—"}</dd>
                </div>
                {row.instrumentId && (
                  <div>
                    <dt>标的</dt>
                    <dd>
                      {[row.instrumentId, row.market]
                        .filter(Boolean)
                        .join(" · ")}
                    </dd>
                  </div>
                )}
                {row.priceLocal != null && row.quoteCurrency && (
                  <div>
                    <dt>本币价格</dt>
                    <dd>
                      {row.priceLocal} {row.quoteCurrency}
                    </dd>
                  </div>
                )}
                {row.usdExchangeRate != null && (
                  <div>
                    <dt>美元汇率</dt>
                    <dd>
                      {[
                        row.usdExchangeRate,
                        row.fxSource,
                        row.fxPricedAt && displayTime(row.fxPricedAt),
                      ]
                        .filter(Boolean)
                        .join(" · ")}
                    </dd>
                  </div>
                )}
                <div>
                  <dt>价格证据</dt>
                  <dd>
                    {row.price
                      ? [
                          usdPrice(row.price.priceUsd) + " USD",
                          row.price.source,
                          displayTime(row.price.pricedAt),
                          row.price.path,
                          row.price.tradingDay &&
                            "交易日 " + row.price.tradingDay,
                          row.price.sourceSession &&
                            equitySessionLabels[row.price.sourceSession],
                          row.price.equityFallback &&
                            equityFallbackLabels[row.price.equityFallback],
                          row.price.verifiedClose && "已核验收盘价",
                          row.price.bidPrice &&
                            "买 " + usdPrice(row.price.bidPrice),
                          row.price.askPrice &&
                            "卖 " + usdPrice(row.price.askPrice),
                        ]
                          .filter(Boolean)
                          .join(" · ")
                      : diagnosticText(row.coverage.reasons) || "—"}
                  </dd>
                </div>
                {row.batchMissingPriceReason && (
                  <div>
                    <dt>原批次缺价</dt>
                    <dd>{diagnosticText([row.batchMissingPriceReason])}</dd>
                  </div>
                )}
                {row.priceSnapshot?.quoteScope && (
                  <div>
                    <dt>本轮报价口径</dt>
                    <dd>
                      {row.priceSnapshot.quoteScope === "okx_usdt_fallback"
                        ? "OKX 回退"
                        : "共享行情"}
                    </dd>
                  </div>
                )}
                {row.priceSnapshot?.reason && (
                  <div>
                    <dt>本轮报价原因</dt>
                    <dd>
                      {priceFailureLabels[row.priceSnapshot.reason] ??
                        row.priceSnapshot.reason}
                    </dd>
                  </div>
                )}
                {row.valuation &&
                  (() => {
                    const {
                      quantity,
                      priceUsd,
                      valueUsd,
                      quantitySource,
                      priceSource,
                    } = row.valuation;
                    const usesPriorQuantity =
                      quantitySource.state === "carried" ||
                      quantitySource.state === "unverified_distribution" ||
                      (quantitySource.observationId !== undefined &&
                        quantitySource.observationId !== o.batchId);
                    const usesPriorPrice =
                      priceUsd !== null &&
                      priceSource.targetAt !== null &&
                      new Date(priceSource.targetAt).getTime() !==
                        new Date(data.targetAt ?? "").getTime();
                    const backfilled = priceSource.state === "backfilled";
                    return (
                      <>
                        {usesPriorQuantity && (
                          <div>
                            <dt>
                              {quantitySource.state ===
                              "unverified_distribution"
                                ? "数量归属待核实"
                                : "沿用数量"}
                            </dt>
                            <dd>
                              {quantityText(
                                row.accountId,
                                row.wallet,
                                row.asset,
                                quantity,
                                row.provider,
                              )}{" "}
                              · {displayTime(quantitySource.sourceAt)}
                            </dd>
                          </div>
                        )}
                        {priceUsd !== null &&
                          row.priceSnapshot?.state !== "not_required" && (
                            <div>
                              <dt>
                                {backfilled
                                  ? "回补行情"
                                  : usesPriorPrice
                                    ? "沿用行情"
                                    : "估值行情"}
                              </dt>
                              <dd>
                                {[
                                  usdPrice(priceUsd) + " USD",
                                  priceSource.quoteSource,
                                  displayTime(
                                    priceSource.sourceAt ??
                                      priceSource.marketAt,
                                  ),
                                  priceSource.sourceSession &&
                                    equitySessionLabels[
                                      priceSource.sourceSession
                                    ],
                                  priceSource.equityFallback &&
                                    equityFallbackLabels[
                                      priceSource.equityFallback
                                    ],
                                ]
                                  .filter(Boolean)
                                  .join(" · ")}
                              </dd>
                            </div>
                          )}
                        {row.valueUsd === null && valueUsd !== null && (
                          <div>
                            <dt>可用估值</dt>
                            <dd>{usdAmount(valueUsd)}</dd>
                          </div>
                        )}
                      </>
                    );
                  })()}
                <div>
                  <dt>组成</dt>
                  <dd>
                    {Object.entries(row.components || {})
                      .map(([key, value]) => {
                        const label = key + ": ";
                        if (!value) return label + "—";
                        if (key === "valuationBlockedReason")
                          return label + diagnosticText([value]);
                        if (amountsHidden && !publicComponents.has(key))
                          return label + MASKED_AMOUNT;
                        return (
                          label +
                          (balanceComponents.has(key)
                            ? holdingFormats(
                                row.accountId,
                                row.provider,
                                row.wallet,
                              ).assetAmount(value, row.asset)
                            : displayEquitySymbols(value))
                        );
                      })
                      .join("；") || "—"}
                  </dd>
                </div>
              </dl>
            ),
          }))}
      />
      {o.staleWallets.length > 0 && (
        <Panel padded aria-labelledby="holdings-stale-title">
          <div className="bf-panel-heading">
            <div>
              <h2 id="holdings-stale-title">上次观察（仅供参考）</h2>
              <p>本批总额与已估值小计仅使用本次采集。</p>
            </div>
          </div>
          <CollectionTable
            title="旧观察明细"
            columns={[
              "账号",
              "钱包",
              "旧观察时间",
              "旧估值（USD）",
              "原因",
              "持仓",
              "仓位",
            ]}
            numeric={[3]}
            empty="暂无旧观察"
          >
            {o.staleWallets.map((row) => {
              const { accountId, wallet } = row;
              const trading = wallet === "trading";
              const format = holdingFormats(accountId, undefined, wallet);
              const source = providerOf(accountId, undefined, wallet);
              const holdings = row.items
                .filter(
                  (item) =>
                    source !== "okx" ||
                    compareDecimal(item.quantity, "0") !== 0,
                )
                .map(
                  (item) =>
                    displayEquitySymbols(item.asset) +
                    " " +
                    quantityText(accountId, wallet, item.asset, item.quantity) +
                    " · " +
                    usdAmount(item.valueUsd) +
                    " USD",
                );
              const positions = row.positions.map(
                ({ symbol, quantity, notional, quantityUnit }) => {
                  const amount = amountsHidden
                    ? MASKED_AMOUNT
                    : trading
                      ? format.positionQuantity(quantity, symbol, quantityUnit)
                      : format.marketQuantity(quantity, symbol, "usdm");
                  const value =
                    notional === null
                      ? "—"
                      : amountsHidden
                        ? MASKED_AMOUNT
                        : trading
                          ? usdAmount(notional) + " USD"
                          : format.marketQuoteAmount(notional, symbol, "usdm");
                  return symbol + " " + amount + " · 名义价值 " + value;
                },
              );
              return (
                <tr key={accountId + "/" + wallet}>
                  <td>{renderAccount(accountId)}</td>
                  <td>{holdingScopeLabel(wallet)}</td>
                  <td>
                    <time dateTime={row.observedAt}>
                      {displayTime(row.observedAt)}
                    </time>
                  </td>
                  <td className="collection-number">
                    {usdAmount(row.valueUsd)}
                  </td>
                  <td className="collection-reason">
                    {row.reason ? diagnosticText([row.reason]) : "—"}
                  </td>
                  <td className="collection-reason">
                    {holdings.join("；") || "—"}
                  </td>
                  <td className="collection-reason">
                    {positions.join("；") || "—"}
                  </td>
                </tr>
              );
            })}
          </CollectionTable>
        </Panel>
      )}
    </>
  );
}
