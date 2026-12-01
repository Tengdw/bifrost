import { displayTime } from "../../shared/displayTime";
import { compareDecimal } from "../../shared/decimal";
import { Positions } from "./Positions";
import { useEffect, useState } from "react";
import { Alert, Button, Segmented, Select, Table } from "antd";
import { latest, RequestError } from "../../api/snapshots";
import type { Account, Group } from "../../api/snapshots";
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
import { assetClassLabel, quantityUnitLabel } from "../../shared/assetLabels";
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
function percentage(ratio: string | null) {
  if (ratio === null) return "—";
  const negative = ratio.startsWith("-");
  const [whole, digits = ""] = (negative ? ratio.slice(1) : ratio).split(".");
  const fraction = digits.padEnd(2, "0");
  const rest = fraction.slice(2).replace(/0+$/, "");
  return (
    (negative ? "-" : "") +
    (whole + fraction.slice(0, 2)).replace(/^0+(?=\d)/, "") +
    (rest ? "." + rest : "") +
    "%"
  );
}
type State =
  | { kind: "loading" | "running" | "login" | "error" | "empty" }
  | { kind: "ready"; data: Awaited<ReturnType<typeof latest>> };
export function Latest({
  accountIds = [],
  revision = 0,
  managed = false,
  accountNames = [],
  onBatchChange,
}: {
  accountIds?: string[];
  revision?: number;
  managed?: boolean;
  accountNames?: Account[];
  onBatchChange?: (batchId: string | null) => void;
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
  const [state, setState] = useState<State>({ kind: "loading" });
  const [attempt, retry] = useState(0);
  const [mode, setMode] = useState("按钱包");
  const [holdingScope, setHoldingScope] = useState<string>();
  const [holdingClass, setHoldingClass] = useState<string>();
  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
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
        if (!controller.signal.aborted)
          setState({
            kind:
              e instanceof RequestError && e.status === 401
                ? "login"
                : e instanceof RequestError && e.missingSnapshot
                  ? "empty"
                  : "error",
          });
      });
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [attempt, accountIds.join(","), revision, onBatchChange]);
  if (state.kind !== "ready")
    return (
      <section className="bf-panel bf-empty-state" aria-live="polite">
        <p>
          {state.kind === "running"
            ? "正在采集，结束后自动读取…"
            : state.kind === "loading"
              ? "正在读取同批持仓…"
              : state.kind === "empty"
                ? "暂无已采集批次"
                : state.kind === "login"
                  ? "会话已过期，请重新登录。"
                  : "读取失败，请重试。"}
        </p>
        {state.kind !== "loading" && state.kind !== "running" && (
          <Button
            onClick={() =>
              state.kind === "login"
                ? window.location.reload()
                : retry(attempt + 1)
            }
          >
            {state.kind === "login" ? "重新登录" : "重新读取"}
          </Button>
        )}
      </section>
    );
  const { overview: o } = state.data;
  const accounts = new Map(
    accountNames.map((account) => [account.id, account]),
  );
  const {
    notices,
    diagnostics,
    uncollectedAccountIds,
    hasObservedPartialEarn,
  } = coverageMessages(o.coverage.reasons, accounts);
  const providers = new Map(
    o.accountRows.map((row) => [row.accountId, row.provider]),
  );
  const providerOf = (id: string, provider?: string, wallet?: string) =>
    provider ||
    providers.get(id) ||
    accounts.get(id)?.provider ||
    (wallet === "trading" ? "okx" : undefined);
  const items = state.data.items.filter(
    (row) =>
      providerOf(row.accountId, row.provider, row.wallet) !== "okx" ||
      compareDecimal(row.quantity, "0") !== 0,
  );
  const unobservedPositionScopes = o.accountRows.flatMap(
    ({ accountId, wallets }) =>
      wallets.flatMap(({ wallet, coverage }) => {
        if (!positionScopes.has(wallet)) return [];
        const reason = coverage.reasons.find(
          (entry) => entry === wallet + " 未观察",
        );
        return reason ? [{ accountId, wallet, reason }] : [];
      }),
  );
  const wallets = mode === "按钱包";
  const groups = wallets
    ? o.allocation.map((g) => ({ ...g, key: g.wallet }))
    : o.assetClassAllocation.map((g) => ({ ...g, key: g.assetClass }));
  const holdingScopes = orderedScopes([
    ...o.allocation.map(({ wallet }) => wallet),
    ...items.map(({ wallet }) => wallet),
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
  const confirmedEmpty = (
    visibleCoverage.length ? visibleCoverage : [o.coverage]
  ).every((coverage) => coverage?.quality === "complete");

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
    quantity: string,
    provider?: string,
  ) {
    if (amountsHidden) return MASKED_AMOUNT;
    const source = providerOf(id, provider, wallet);
    const f = formats(source);
    return source === "okx"
      ? f.holdingQuantity(quantity, asset)
      : f.assetAmount(quantity, asset);
  }

  return (
    <>
      <section
        className="bf-panel bf-holdings-summary"
        aria-labelledby="holdings-summary-title"
      >
        <div className="bf-panel-heading">
          <div>
            <h2 id="holdings-summary-title">本批资产</h2>
            <p className="bf-observed-at">
              <span>{managed ? "所选账号" : "合成账号"} · 观察时间</span>
              {o.observedAt ? (
                <time dateTime={o.observedAt}>{displayTime(o.observedAt)}</time>
              ) : (
                <span>{hasObservedPartialEarn ? "—" : "暂无成功观察"}</span>
              )}
            </p>
          </div>
        </div>
        <dl className="metrics">
          <div>
            <dt>组合总额（USD）</dt>
            <dd>
              <strong>{usdAmount(o.totalUsd)}</strong>
            </dd>
          </div>
          <div>
            <dt>已估值小计（USD）</dt>
            <dd>
              <strong>{usdAmount(o.pricedSubtotalUsd)}</strong>
            </dd>
          </div>
        </dl>
        {notices.length > 0 && (
          <Alert type="warning" showIcon message={diagnosticText(notices)} />
        )}
        {diagnostics.length > 0 && (
          <details>
            <summary>采集诊断</summary>
            <div>{diagnosticText(diagnostics)}</div>
          </details>
        )}
      </section>
      <section className="bf-panel" aria-labelledby="holdings-allocation-title">
        <div className="bf-panel-heading">
          <h2 id="holdings-allocation-title">资产分布</h2>
          <Segmented
            aria-label="资产分布方式"
            value={mode}
            options={["按钱包", "按资产类别"]}
            onChange={setMode}
          />
        </div>
        <Table
          size="small"
          pagination={false}
          scroll={{ x: 600 }}
          dataSource={groups}
          columns={[
            {
              title: "分组",
              dataIndex: "key",
              render: wallets ? holdingScopeLabel : assetClassLabel,
            },
            {
              title: wallets ? "钱包总额（USD）" : "类别总额（USD）",
              dataIndex: "valueUsd",
              align: "right",
              render: usdAmount,
            },
            {
              title: "已估值小计（USD）",
              dataIndex: "pricedSubtotalUsd",
              align: "right",
              render: usdAmount,
            },
            ...(groups.some((g) => g.share !== null)
              ? [
                  {
                    title: "占比",
                    dataIndex: "share",
                    align: "right",
                    render: percentage,
                  } as const,
                ]
              : []),
            {
              title: "说明",
              render: (_: unknown, r: Group) =>
                diagnosticText(
                  coverageMessages(r.coverage.reasons, accounts, true).notices,
                ) || (r.coverage.quality === "complete" ? "完整" : "部分覆盖"),
            },
          ]}
        />
      </section>
      <section className="bf-panel" aria-labelledby="holdings-items-title">
        <div className="bf-panel-heading">
          <div>
            <h2 id="holdings-items-title">同批持仓明细</h2>
            <p>展开持仓查阅观察时间、价格证据和余额组成。</p>
          </div>
          <div className="bf-actions">
            {holdingScopes.length > 0 && (
              <Select
                aria-label="持仓钱包"
                value={visibleScope ?? ""}
                onChange={setHoldingScope}
                options={[
                  { value: "", label: "全部钱包" },
                  ...holdingScopes.map((value) => ({
                    value,
                    label: holdingScopeLabel(value),
                  })),
                ]}
              />
            )}
            {holdingClasses.size > 0 && (
              <Select
                aria-label="持仓类别"
                value={visibleClass ?? ""}
                onChange={setHoldingClass}
                options={[
                  { value: "", label: "全部类别" },
                  ...Array.from(holdingClasses, (value) => ({
                    value,
                    label: assetClassLabel(value),
                  })),
                ]}
              />
            )}
          </div>
        </div>
        <Table
          rowKey={(i) => [i.accountId, i.wallet, i.itemKey].join("/")}
          pagination={false}
          size="small"
          scroll={{ x: 520 }}
          dataSource={[...visibleItems].sort((left, right) =>
            compareUsdDescending(left.valueUsd, right.valueUsd),
          )}
          expandable={{
            expandedRowRender: (row) => (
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
          }}
          locale={{
            emptyText: confirmedEmpty
              ? "已确认空仓"
              : "本批持仓未观察或不完整，请查看缺失原因",
          }}
          columns={[
            {
              title: "资产",
              dataIndex: "asset",
              render: (_: unknown, row) => (
                <strong>
                  {displayEquitySymbols(row.underlyingSymbol || row.asset)}
                  {row.market && " · " + row.market}
                </strong>
              ),
            },
            { title: "账号", dataIndex: "accountId", render: renderAccount },
            {
              title: "数量",
              dataIndex: "quantity",
              align: "right",
              render: (_, row) => {
                const amount = quantityText(
                  row.accountId,
                  row.wallet,
                  row.asset,
                  row.quantity,
                  row.provider,
                );
                return [amount, quantityUnitLabel(row.quantityUnit)]
                  .filter(Boolean)
                  .join(" ");
              },
            },
            {
              title: "估值（USD）",
              dataIndex: "valueUsd",
              align: "right",
              onHeaderCell: () => ({ "aria-sort": "descending" }),
              render: usdAmount,
            },
            {
              title: "钱包",
              dataIndex: "wallet",
              render: holdingScopeLabel,
            },
          ]}
        />
      </section>
      {o.staleWallets.length > 0 && (
        <section className="bf-panel" aria-labelledby="holdings-stale-title">
          <div className="bf-panel-heading">
            <div>
              <h2 id="holdings-stale-title">上次观察（仅供参考）</h2>
              <p>本批总额与已估值小计仅使用本次采集。</p>
            </div>
          </div>
          <Table
            size="small"
            rowKey={(r) => r.accountId + "/" + r.wallet}
            dataSource={o.staleWallets}
            pagination={false}
            scroll={{ x: 700 }}
            columns={[
              { title: "账号", dataIndex: "accountId", render: renderAccount },
              {
                title: "钱包",
                dataIndex: "wallet",
                render: holdingScopeLabel,
              },
              {
                title: "旧观察时间",
                dataIndex: "observedAt",
                render: displayTime,
              },
              {
                title: "旧估值（USD）",
                dataIndex: "valueUsd",
                render: usdAmount,
              },
              {
                title: "原因",
                dataIndex: "reason",
                render: (reason: string | null) =>
                  amountsHidden && reason ? maskDiagnostic(reason) : reason,
              },
              {
                title: "持仓",
                render: (_: unknown, r: (typeof o.staleWallets)[number]) =>
                  r.items
                    .filter(
                      (i) =>
                        providerOf(r.accountId, undefined, r.wallet) !==
                          "okx" || compareDecimal(i.quantity, "0") !== 0,
                    )
                    .map(
                      (i) =>
                        displayEquitySymbols(i.asset) +
                        " " +
                        quantityText(
                          r.accountId,
                          r.wallet,
                          i.asset,
                          i.quantity,
                        ) +
                        " · " +
                        usdAmount(i.valueUsd) +
                        " USD",
                    )
                    .join("；"),
              },
              {
                title: "仓位",
                render: (_: unknown, r: (typeof o.staleWallets)[number]) =>
                  r.positions
                    .map((position) => {
                      const { symbol, quantity, notional, quantityUnit } =
                        position;
                      const trading = r.wallet === "trading";
                      const format = holdingFormats(
                        r.accountId,
                        undefined,
                        r.wallet,
                      );
                      const amount = amountsHidden
                        ? MASKED_AMOUNT
                        : trading
                          ? format.positionQuantity(
                              quantity,
                              symbol,
                              quantityUnit,
                            )
                          : format.marketQuantity(quantity, symbol, "usdm");
                      const value =
                        notional === null
                          ? "—"
                          : amountsHidden
                            ? MASKED_AMOUNT
                            : trading
                              ? usdAmount(notional) + " USD"
                              : format.marketQuoteAmount(
                                  notional,
                                  symbol,
                                  "usdm",
                                );
                      return symbol + " " + amount + " · 名义价值 " + value;
                    })
                    .join("；"),
              },
            ]}
          />
        </section>
      )}
      {managed && (
        <Positions
          accountIds={accountIds}
          accountNames={accountNames}
          batchId={o.batchId}
          complete={o.coverage.quality === "complete"}
          unobservedScopes={unobservedPositionScopes}
          uncollectedAccountIds={uncollectedAccountIds}
        />
      )}
    </>
  );
}
