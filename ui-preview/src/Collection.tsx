import type { ReactNode } from "react";
import { useEffect, useRef, useState } from "react";
import { MASKED_AMOUNT, useAmountsHidden } from "../../web/src/shared/amountPrivacy";
import {
  CollectionChip as Chip,
  CollectionLayout,
  CollectionToolbar,
  collectionTabs,
} from "../../web/src/features/holdings/CollectionLayout";
import {
  HoldingsDistribution,
  HoldingsSummary,
  HoldingsTable,
} from "../../web/src/features/holdings/HoldingsView";
import { PositionsView } from "../../web/src/features/holdings/PositionsView";
import type { PositionDirection } from "../../web/src/features/holdings/PositionsView";
import { directionLabels, ReplayForm } from "../../web/src/features/replay/ReplayForm";
import type { ReplayDraft } from "../../web/src/features/replay/ReplayForm";
import { ReplayResultView } from "../../web/src/features/replay/ReplayResultView";
import type { ReplayEventRow } from "../../web/src/features/replay/ReplayResultView";
import { accounts, latestDate, positions } from "./data";
import type { PreviewScenario } from "./data";
import "./collection.css";
import type { CollectionCounts, CollectionPriceDetail, readCollectionPriceHistory } from "../../web/src/api/collectionProgress";
import { CollectionPriceDetails } from "../../web/src/features/holdings/CollectionPriceDetails";
import { previewPriceHistory, previewPrices } from "./CollectionPriceDetailsExample";
import { CollectionProgress } from "../../web/src/features/holdings/CollectionProgress";
import { equityFallbackLabels, equitySessionLabels } from "../../web/src/shared/assetLabels";
import { displayTime } from "../../web/src/shared/displayTime";
import { CollectionDiagnosticsExample } from "./CollectionDiagnosticsExample";

type Page = "holdings" | "prices" | "positions" | "replay";
type Scenario = PreviewScenario | "empty" | "error";
type AccountIndex = 0 | 1;
type Wallet = "spot" | "funding" | "earn" | "usdm" | "trading";
type Direction = "long" | "short";
type FormatAmount = (value: number | null, digits?: number, signed?: boolean) => string;

interface CollectionProps {
  page: Page | null;
  disabled: string[];
  addedAccounts: { id: string; name: string }[];
  onCollected: () => void;
  scenario: Scenario;
  account: string;
  onAccount: (account: string) => void;
  replayReturn?: ReactNode;
}

interface Batch {
  accounts: AccountIndex[];
  wallets: Wallet[];
  targetAt: number;
}

const walletLabels: Record<Wallet, string> = {
  spot: "现货",
  funding: "资金",
  earn: "赚币",
  usdm: "合约",
  trading: "交易账户",
};
const accountWallets: Wallet[][] = [
  ["spot", "funding", "earn", "usdm"],
  ["funding", "earn", "trading"],
];
const allWallets: Wallet[] = ["spot", "funding", "earn", "usdm", "trading"];
const tabs = collectionTabs.map((tab) => ({ ...tab, href: "#/" + tab.page }));
const startReplayDate = "2026-11-06";
const initialObservation = Date.parse(latestDate + "T14:30:00+08:00");
const initialBatch: Batch = { accounts: [0, 1], wallets: allWallets, targetAt: initialObservation };

type AccountBatches = Partial<Record<AccountIndex, Batch>>;

function latestBatch(batches: AccountBatches, indices: AccountIndex[]): Batch | undefined {
  let latest: Batch | undefined;
  for (const index of indices) {
    const batch = batches[index];
    if (batch && (!latest || batch.targetAt > latest.targetAt)) latest = batch;
  }
  return latest;
}

const readPreviewPriceHistory: typeof readCollectionPriceHistory =
  async (instrument, scope) => previewPriceHistory(initialObservation, instrument, scope);
const observationClock = new Intl.DateTimeFormat("sv-SE", {
  timeZone: "Asia/Shanghai",
  dateStyle: "short",
  timeStyle: "short",
});

function numberText(value: number, digits?: number, signed = false) {
  return value.toLocaleString("en-US", {
    minimumFractionDigits: digits ?? 0,
    maximumFractionDigits: digits ?? 6,
    signDisplay: signed ? "exceptZero" : "auto",
  });
}

const observationTime = observationClock.format(initialObservation);

function WalletPicker({
  available,
  selected,
  onChange,
  disabled,
}: {
  available: Wallet[];
  selected: Wallet[];
  onChange: (wallets: Wallet[]) => void;
  disabled: boolean;
}) {
  const picker = useRef<HTMLDetailsElement>(null);
  useEffect(() => {
    function closeOutside(event: PointerEvent) {
      if (picker.current?.open && event.target instanceof Node && !picker.current.contains(event.target)) {
        picker.current.open = false;
      }
    }
    document.addEventListener("pointerdown", closeOutside);
    return () => document.removeEventListener("pointerdown", closeOutside);
  }, []);

  return (
    <div className="collection-field collection-wallet-field">
      <span className="muted" id="collection-wallet-label">
        刷新钱包
      </span>
      <details
        ref={picker}
        className="collection-wallet-picker"
        onKeyDown={(event) => {
          if (event.key === "Escape" && event.currentTarget.open) {
            event.currentTarget.open = false;
            event.currentTarget.querySelector("summary")?.focus();
          }
        }}
      >
        <summary
          id="collection-wallet-selection"
          aria-labelledby="collection-wallet-label collection-wallet-selection"
        >
          {selected.map((wallet) => walletLabels[wallet]).join("、") || "请选择钱包"}
        </summary>
        <fieldset
          className="panel collection-wallet-options"
          aria-labelledby="collection-wallet-label"
          disabled={disabled}
        >
          {available.map((wallet) => (
            <label key={wallet}>
              <input
                type="checkbox"
                checked={selected.includes(wallet)}
                onChange={(event) => {
                  const next = event.target.checked
                    ? [...selected, wallet]
                    : selected.filter((item) => item !== wallet);
                  onChange(available.filter((item) => next.includes(item)));
                }}
              />
              {walletLabels[wallet]}
            </label>
          ))}
        </fieldset>
      </details>
    </div>
  );
}

export function Collection({
  page,
  scenario,
  account,
  onAccount,
  replayReturn,
  disabled,
  addedAccounts,
  onCollected,
}: CollectionProps) {
  const amountsHidden = useAmountsHidden();
  const [walletSelection, setWalletSelection] = useState<Wallet[] | null>(null);
  const [collected, setCollected] = useState<AccountBatches>({});
  const [failed, setFailed] = useState<AccountBatches>({});
  const [quantityAttempt, setQuantityAttempt] = useState<{ batch: Batch; scenario: Scenario } | null>(null);
  const [pending, setPending] = useState<"read" | "collect" | null>(null);
  const [feedback, setFeedback] = useState<{ scenario: Scenario; account: string; text: string } | null>(
    null,
  );
  const [distribution, setDistribution] = useState<"wallet" | "category">("wallet");
  const [direction, setDirection] = useState<PositionDirection>("all");
  const [replay, setReplay] = useState(initialReplay);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const accountIndices: AccountIndex[] = account === "0" ? [0] : account === "1" ? [1] : [0, 1];
  const added = addedAccounts.find((item) => item.id === account);
  const enabled = accountIndices.filter((index) => !disabled.includes(String(index)));
  const batch = latestBatch(collected, accountIndices) ?? initialBatch;
  const availableWallets = allWallets.filter((wallet) =>
    accountIndices.some((index) => accountWallets[index].includes(wallet)),
  );
  const refreshWallets = availableWallets.filter((wallet) =>
    enabled.some((index) => accountWallets[index].includes(wallet)),
  );
  const selectedWallets = refreshWallets.filter((wallet) => walletSelection?.includes(wallet) ?? true);

  useEffect(
    () => () => {
      if (timer.current !== null) clearTimeout(timer.current);
    },
    [],
  );

  useEffect(() => {
    setWalletSelection(null);
    setFeedback(null);
  }, [account, scenario]);
  if (!page) return null;
  function formatAmount(value: number | null, digits?: number, signed?: boolean) {
    if (value === null) return "—";
    return amountsHidden ? MASKED_AMOUNT : numberText(value, digits, signed);
  }

  function pickAccount(next: string) {
    setWalletSelection(null);
    setFeedback(null);
    onAccount(next);
  }

  function refresh(action: "read" | "collect") {
    if (pending || added || (action === "collect" && !selectedWallets.length)) return;
    const nextBatch = action === "collect" ? {
      accounts: enabled.filter((index) => selectedWallets.some((wallet) => accountWallets[index].includes(wallet))),
      wallets: selectedWallets,
      targetAt: Math.max(
        latestBatch(collected, initialBatch.accounts)?.targetAt ?? initialObservation,
        latestBatch(failed, initialBatch.accounts)?.targetAt ?? initialObservation,
      ) + 15 * 60 * 1000,
    } : null;
    if (nextBatch) setQuantityAttempt({ batch: nextBatch, scenario });
    setPending(action);
    setFeedback(null);
    timer.current = setTimeout(() => {
      timer.current = null;
      setPending(null);
      setQuantityAttempt(null);
      if (scenario === "error") {
        if (nextBatch) {
          setFailed((previous) => ({
            ...previous,
            ...Object.fromEntries(nextBatch.accounts.map((index) => [index, nextBatch])),
          }));
        }
        setFeedback({
          scenario,
          account,
          text: action === "read" ? "读取失败，请重新读取。" : "采集失败，请重试。",
        });
        return;
      }
      if (nextBatch) {
        setCollected((previous) => ({
          ...previous,
          ...Object.fromEntries(nextBatch.accounts.map((index) => [index, nextBatch])),
        }));
        setFailed((previous) => {
          const remaining = { ...previous };
          for (const index of nextBatch.accounts) delete remaining[index];
          return remaining;
        });
        if (scenario === "empty") onCollected();
      }
      setFeedback({ scenario, account, text: action === "read" ? "已重新读取示例批次。" : "模拟采集完成。" });
    }, 400);
  }

  const operationMessage =
    pending === "read"
      ? "正在读取示例批次…"
      : pending === "collect"
        ? "正在模拟采集…"
        : feedback?.scenario === scenario && feedback.account === account
          ? feedback.text
          : "";

  const quantityIndices = account === "all" ? enabled : accountIndices;
  const running = quantityAttempt?.scenario === scenario &&
    quantityAttempt.batch.accounts.some((index) => quantityIndices.includes(index))
    ? quantityAttempt.batch : undefined;
  const failedBatch = scenario === "error" ? latestBatch(failed, quantityIndices) : undefined;
  const quantityBatch = running ?? failedBatch ?? latestBatch(collected, quantityIndices) ?? initialBatch;
  const quantityState = running ? "running" : failedBatch ? "failed" : "succeeded";
  const walletTasks = added || (scenario === "empty" && !running) ? 0 : quantityIndices
    .flatMap((index) => allWallets.filter((wallet) => wasCollected(quantityBatch, index, wallet)))
    .length;
  const counts = (values: Partial<CollectionCounts> = {}): CollectionCounts => ({
    total: 0, succeeded: 0, failed: 0, running: 0, waitingRetry: 0,
    queued: 0, interrupted: 0, other: 0, ...values,
  });
  const prices = previewPrices(initialObservation, scenario === "empty");

  return (
    <CollectionLayout
      observation={
        scenario === "error" || scenario === "empty" || added ? "—" : "北京时间 " + observationTime
      }
      tabs={tabs}
      activeTab={page}
      replayReturn={replayReturn}
      controls={
        <CollectionToolbar
          canRead={pending === null && !added}
          canCollect={!added && enabled.length > 0 && selectedWallets.length > 0}
          busy={pending !== null}
          onRead={() => refresh("read")}
          onCollect={() => refresh("collect")}
          filters={
            <>
              <label className="collection-field collection-account">
                <span className="muted">账号范围</span>
                <select
                  aria-label="账号范围"
                  value={account}
                  onChange={(event) => pickAccount(event.target.value)}
                  disabled={pending !== null}
                >
                  <option value="all">全部账号（已有快照）</option>
                  {addedAccounts.map((item) => (
                    <option value={item.id} key={item.id}>
                      {item.name}
                    </option>
                  ))}
                  {accounts.map(({ id, name }) => (
                    <option key={id} value={id}>
                      {name}（已选1）
                    </option>
                  ))}
                </select>
              </label>
              {!added && (
                <WalletPicker
                  available={refreshWallets}
                  selected={selectedWallets}
                  onChange={setWalletSelection}
                  disabled={pending !== null || !enabled.length}
                />
              )}
            </>
          }
        >
          <CollectionProgress
            error={scenario === "error"}
            quantityError={scenario === "error" && quantityIndices.length > 0 && !running && !failedBatch}
            quantity={{
              targetAt: walletTasks ? new Date(quantityBatch.targetAt).toISOString() : null,
              ...counts({ total: walletTasks, [quantityState]: walletTasks }),
            }}
            prices={prices}
          />
          <div
            className={
              scenario === "error" && !pending
                ? "negative collection-operation"
                : "muted collection-operation"
            }
            role="status"
          >
            {added
              ? "新账号无预设采集数据。"
              : !enabled.length
                ? "账号已停用，仅可查看历史。"
                : operationMessage}
          </div>
        </CollectionToolbar>
      }
    >
      {page === "holdings" && (
        <CollectionDiagnosticsExample
          accountNames={new Map(accounts.map(({ id, name }) => [id, name]))}
          selected={account === "all" ? [] : [account]}
        />
      )}
      {page === "prices" ? (
        <CollectionPriceDetails
          round={prices}
          error={scenario === "error"}
          loadHistory={readPreviewPriceHistory}
        />
      ) : added || scenario === "empty" ? (
        <section className="panel blank-state">
          <h2>暂无采集快照</h2>
          <p className="muted">
            {added ? "当前账号仅用于模拟绑定，请选择已有快照的账号。" : "点击立即采集，生成首批示例数据。"}
          </p>
        </section>
      ) : page === "replay" ? (
        <Replay
          account={account}
          scenario={scenario}
          query={replay}
          onQuery={setReplay}
          onChooseMain={() => pickAccount("0")}
          busy={pending !== null}
          amount={formatAmount}
        />
      ) : page === "positions" ? (
        <Positions
          indices={accountIndices}
          batch={batch}
          failed={scenario === "error"}
          direction={direction}
          onDirection={setDirection}
        />
      ) : scenario === "error" ? (
        <section className="panel padded collection-state" role="alert">
          <h2>持仓明细读取失败</h2>
          <p className="muted">请重新读取示例批次。</p>
        </section>
      ) : (
        <Holdings
          indices={accountIndices}
          wallets={availableWallets}
          batch={batch}
          scenario={scenario}
          amount={formatAmount}
          distribution={distribution}
          stockPrice={prices.details?.find((row) => row.instrument === "legacy:us_equity:MU")?.price}
          onDistribution={setDistribution}
        />
      )}
    </CollectionLayout>
  );
}

function wasCollected(batch: Batch, index: AccountIndex, wallet: Wallet) {
  return (
    accountWallets[index].includes(wallet) && batch.accounts.includes(index) && batch.wallets.includes(wallet)
  );
}

function wasAccountCollected(batch: Batch, index: AccountIndex) {
  return accountWallets[index].some((wallet) => wasCollected(batch, index, wallet));
}

const contractPositions = [
  {
    index: 0,
    symbol: "BTCUSDT",
    base: "BTC",
    direction: "long",
    mode: "双向持仓",
    margin: "逐仓",
    quantity: 10,
    pnl: 2,
    notional: 600,
  },
  {
    index: 0,
    symbol: "ETHUSDT",
    base: "ETH",
    direction: "short",
    mode: "双向持仓",
    margin: "全仓",
    quantity: 100,
    pnl: -1,
    notional: 200,
  },
  {
    index: 1,
    symbol: "BTC-USDT-SWAP",
    base: "BTC",
    direction: "long",
    mode: "单向持仓",
    margin: "全仓",
    quantity: 20,
    pnl: 3.4,
    notional: 1200,
  },
] satisfies {
  index: AccountIndex;
  direction: Direction;
  symbol: string;
  base: string;
  mode: string;
  margin: string;
  quantity: number;
  pnl: number;
  notional: number;
}[];

function Positions({
  indices,
  batch,
  failed,
  direction,
  onDirection,
}: {
  indices: AccountIndex[];
  batch: Batch;
  failed: boolean;
  direction: PositionDirection;
  onDirection: (direction: PositionDirection) => void;
}) {
  if (failed) {
    return (
      <PositionsView
        state={{ kind: "error", message: "合约仓位读取失败，请重新读取示例批次。" }}
        direction={direction}
        onDirection={onDirection}
      />
    );
  }
  const observed = indices.filter((index) => wasCollected(batch, index, index === 0 ? "usdm" : "trading"));
  const notices = indices.filter((index) => !observed.includes(index)).map((index) => ({
    id: String(index),
    text: accounts[index].name + " · " +
      (wasAccountCollected(batch, index) ? "本批未采集合约仓位" : "本批未采集"),
  }));
  const rows = contractPositions.filter((row) => observed.includes(row.index)).map((row) => ({
    id: row.index + row.symbol + row.direction,
    account: accounts[row.index].name,
    symbol: row.symbol,
    side: row.direction,
    mode: row.mode,
    marginMode: row.margin,
    quantity: numberText(row.quantity / 1000, 3) + " " + row.base,
    marginAsset: "USDT",
    unrealized: numberText(row.pnl, 2, true) + " USDT",
    pnlSign: Math.sign(row.pnl),
    notional: numberText(row.notional, 2) + " USDT",
  }));
  return (
    <PositionsView
      state={{
        kind: "ready",
        rows,
        notices,
        empty: observed.length ? "已确认无合约仓位" : "本批暂无合约仓位数据",
      }}
      direction={direction}
      onDirection={onDirection}
    />
  );
}

interface Holding {
  index: AccountIndex;
  wallet: Wallet;
  symbol: string;
  cents: number | null;
  quantity: number | null;
}

const referencePriceCents: Partial<Record<string, number>> = { USDT: 99.96, ETH: 200_000 };

function holdingQuantity(index: AccountIndex, symbol: string, wallet: Wallet, cents: number | null) {
  if (symbol === "MU") return 2;
  if (index === 0 && wallet === "spot") {
    const trade = replayTrades.find((entry) => entry.wallet === "spot" && entry.asset === symbol);
    if (trade) return trade.closing / 1000;
  }
  // 策略账号交易账户的净权益单独估值，合成数据没有对应的币种持仓数量。
  const price = referencePriceCents[symbol];
  return cents === null || wallet === "trading" || !price ? null : cents / price;
}

function summarize(rows: Holding[], unobserved: boolean, observedEmpty = false) {
  const missing = rows.filter((row) => row.cents === null);
  const priced = rows.flatMap((row) => (row.cents === null ? [] : [row.cents]));
  const complete = !unobserved && !missing.length;
  const subtotal =
    complete || priced.length || observedEmpty ? priced.reduce((sum, cents) => sum + cents, 0) / 100 : null;
  return { missing, subtotal, total: complete ? subtotal : null, unobserved };
}

function Holdings({
  indices,
  wallets,
  batch,
  scenario,
  amount,
  distribution,
  stockPrice,
  onDistribution,
}: {
  indices: AccountIndex[];
  wallets: Wallet[];
  batch: Batch;
  scenario: Exclude<Scenario, "error">;
  amount: FormatAmount;
  distribution: "wallet" | "category";
  stockPrice?: CollectionPriceDetail["price"];
  onDistribution: (distribution: "wallet" | "category") => void;
}) {
  const rows: Holding[] =
    scenario === "empty"
      ? []
      : indices.flatMap((index) =>
          positions(index, scenario).flatMap(({ wallet, symbol, cents }) => {
            const scope = wallets.find((candidate) => candidate === wallet);
            if (!scope || !wasCollected(batch, index, scope)) return [];
            return [
              { index, wallet: scope, symbol, cents, quantity: holdingQuantity(index, symbol, scope, cents) },
            ];
          }),
        );
  const uncollected = indices.filter((index) => !wasAccountCollected(batch, index));
  const coverage = wallets.map((wallet) => {
    const expected = indices.filter((index) => accountWallets[index].includes(wallet));
    const omitted = expected.filter((index) => !wasCollected(batch, index, wallet));
    return { wallet, omitted, observed: expected.length > omitted.length };
  });
  const incompleteCoverage = coverage.some(({ omitted }) => omitted.length > 0);
  const observedEmpty = scenario === "empty" && coverage.some(({ observed }) => observed);
  const summary = summarize(rows, incompleteCoverage, observedEmpty);
  const groups =
    distribution === "wallet"
      ? coverage.map(({ wallet, omitted, observed }) => ({
          key: wallet,
          label: walletLabels[wallet],
          ...summarize(
            rows.filter((row) => row.wallet === wallet),
            !!omitted.length,
            scenario === "empty" && observed,
          ),
        }))
      : [
          {
            key: "other",
            label: "其他资产",
            ...summarize(
              rows.filter((row) => row.symbol !== "MU"),
              incompleteCoverage,
              observedEmpty,
            ),
          },
          ...(indices.includes(0)
            ? [
                {
                  key: "equity",
                  label: "美股",
                  ...summarize(
                    rows.filter((row) => row.symbol === "MU"),
                    !wasCollected(batch, 0, "funding"),
                  ),
                },
              ]
            : []),
        ];
  const scopes = indices.flatMap((index) =>
    wallets.filter((wallet) => accountWallets[index].includes(wallet)).map((wallet) => ({ index, wallet })),
  );
  const completeCount = scopes.filter(({ index, wallet }) =>
    wasCollected(batch, index, wallet) &&
    !summary.missing.some((row) => row.index === index && row.wallet === wallet),
  ).length;
  const denominator = summary.subtotal ?? 0;
  const unobservedWallets = coverage
    .map(({ wallet, omitted }) => ({
      wallet,
      omitted: omitted.filter((index) => !uncollected.includes(index)),
    }))
    .filter(({ omitted }) => omitted.length > 0);

  return (
    <>
      <HoldingsSummary
        statusSummary={`${indices.length} 个账号 · ${completeCount} / ${scopes.length} 项估值完整`}
        total={amount(summary.total, 2)}
        subtotal={amount(summary.subtotal, 2)}
        complete={summary.total !== null}
        reason={
          incompleteCoverage
            ? "本批钱包覆盖不完整"
            : summary.missing.length
              ? "因存在未定价资产，完整总额暂不可计算"
              : "涵盖所选账号的全部钱包"
        }
        status={
          <>
            <div className="between collection-status-item">
              <div>
                <span className="muted">采集状态</span>
                <p>
                  {incompleteCoverage
                    ? uncollected.length === indices.length
                      ? "所选账号暂无本批观察"
                      : "部分钱包已有本批观察"
                    : "所选账号的钱包均已采集"}
                </p>
              </div>
              <Chip tone={incompleteCoverage ? "bad" : "good"}>
                {incompleteCoverage ? "覆盖不全" : "已采集"}
              </Chip>
            </div>
            {uncollected.map((index) => (
              <p className="muted" key={index}>
                {accounts[index].name} · 本批未采集
              </p>
            ))}
            {unobservedWallets.map(({ wallet, omitted }) => (
              <p className="muted" key={wallet}>
                {omitted.map((index) => accounts[index].name).join("、")} {walletLabels[wallet]}未采集
              </p>
            ))}
            <div className="between collection-status-item">
              <div>
                <span className="muted">估值完整性</span>
                <p>
                  {summary.missing.length
                    ? summary.missing
                        .map(({ wallet, symbol }) => walletLabels[wallet] + " " + symbol)
                        .join("、") + "缺价"
                    : incompleteCoverage
                      ? "等待完整的钱包观察"
                      : "本批持仓估值完整"}
                </p>
              </div>
              <Chip tone={summary.total === null ? "bad" : "good"}>
                {summary.missing.length ? "缺价" : incompleteCoverage ? "待确认" : "完整"}
              </Chip>
            </div>
          </>
        }
      />
      <HoldingsDistribution
        mode={distribution}
        labels={{ wallet: "钱包", category: "类别" }}
        onMode={onDistribution}
        chartNote="占比按已估值小计计算，缺价持仓不计入分母"
        chartAmount={amount(summary.subtotal, 0)}
        groups={groups.map((group) => ({
          key: group.key,
          label: group.label,
          valueUsd: group.subtotal?.toString() ?? null,
          total: group.total === null ? null : amount(group.total, 2),
          subtotal: amount(group.subtotal, 2),
          zero: group.total === 0 && amount(group.total, 2) !== MASKED_AMOUNT,
          share: group.subtotal !== null && denominator > 0 ? String(group.subtotal / denominator) : null,
          shareText:
            group.subtotal !== null && denominator > 0
              ? numberText((100 * group.subtotal) / denominator, 1) + "%"
              : group.missing.length
                ? "缺价"
                : group.unobserved
                  ? "待确认"
                  : "—",
          note: group.missing.length ? group.missing.length + " 项缺价" : undefined,
        }))}
      />
      <HoldingsTable
        notices={unobservedWallets.length > 0 && unobservedWallets.map(({ wallet, omitted }) => (
          <p key={wallet}>{omitted.map((index) => accounts[index].name).join("、")} · {walletLabels[wallet]} · 数量快照未采集</p>
        ))}
        empty={incompleteCoverage ? "本批暂无所选范围的持仓记录" : "本批已确认无持仓"}
        rows={rows.map((row) => ({
          key: [row.index, row.wallet, row.symbol].join("/"),
          symbol: row.wallet === "trading" ? "净权益" : row.symbol,
          account: accounts[row.index].name,
          wallet: walletLabels[row.wallet],
          quantity: amount(row.quantity) + (row.symbol === "MU" ? " 股" : ""),
          value: amount(row.cents === null ? null : row.cents / 100, 2),
          quantityState: "succeeded",
          priceState: row.wallet === "trading" || row.quantity === 0
            ? "not_required"
            : row.cents === null ? "failed" : "succeeded",
          evidence: (
            <dl className="bf-holding-evidence">
              <div><dt>观察时间</dt><dd>{observationTime}</dd></div>
              {row.symbol === "MU" && <div><dt>价格证据</dt><dd>{row.cents === null || !stockPrice
                ? "缺少有效美股行情"
                : [
                    stockPrice.priceUsd + " USD",
                    stockPrice.source,
                    displayTime(stockPrice.marketAt),
                    stockPrice.sourceSession && equitySessionLabels[stockPrice.sourceSession],
                    stockPrice.equityFallback && equityFallbackLabels[stockPrice.equityFallback],
                  ].filter(Boolean).join(" · ")}</dd></div>}
            </dl>
          ),
        }))}
      />
    </>
  );
}

interface ReplayTrade {
  id: string;
  wallet: ReplayDraft["wallet"];
  asset: string;
  positionSide: ReplayDraft["positionSide"];
  pair: string;
  base: string;
  opening: number;
  closing: number;
  ordered: number;
  change: number;
  side: "buy" | "sell";
  price: number;
  fee: number;
}

const initialReplay: ReplayDraft = {
  wallet: "spot",
  asset: "BTC",
  positionSide: "LONG",
  from: startReplayDate,
  to: latestDate,
};
const replayTrades: ReplayTrade[] = [
  {
    id: "001",
    wallet: "spot",
    asset: "BTC",
    positionSide: "LONG",
    pair: "BTCUSDT",
    base: "BTC",
    opening: 1000,
    closing: 1049,
    ordered: 100,
    change: 50,
    side: "buy",
    price: 60_000,
    fee: 3,
  },
  {
    id: "002",
    wallet: "spot",
    asset: "BNB",
    positionSide: "LONG",
    pair: "BNBUSDT",
    base: "BNB",
    opening: 600,
    closing: 620,
    ordered: 20,
    change: 20,
    side: "buy",
    price: 680,
    fee: 0.01,
  },
  {
    id: "003",
    wallet: "usdm",
    asset: "BTCUSDT",
    positionSide: "LONG",
    pair: "BTCUSDT",
    base: "BTC",
    opening: 5,
    closing: 10,
    ordered: 5,
    change: 5,
    side: "buy",
    price: 60_000,
    fee: 0.15,
  },
  {
    id: "004",
    wallet: "usdm",
    asset: "ETHUSDT",
    positionSide: "SHORT",
    pair: "ETHUSDT",
    base: "ETH",
    opening: 50,
    closing: 100,
    ordered: 50,
    change: 50,
    side: "sell",
    price: 2_000,
    fee: 0.05,
  },
];

function Replay({
  account,
  scenario,
  query,
  onQuery,
  onChooseMain,
  busy,
  amount,
}: {
  account: string;
  scenario: Scenario;
  query: ReplayDraft;
  onQuery: (query: ReplayDraft) => void;
  onChooseMain: () => void;
  busy: boolean;
  amount: FormatAmount;
}) {
  if (account !== "0") {
    return (
      <section className="panel padded collection-state">
        <h2>交易重放</h2>
        <p className="muted">
          {account === "1"
            ? "策略账号暂未接入交易重放，请选择主账号。"
            : "交易重放需要选择单个账号，请选择主账号。"}
        </p>
        <button type="button" className="primary" onClick={onChooseMain} disabled={busy}>
          选择主账号 · 币安
        </button>
      </section>
    );
  }
  return <PreviewReplay scenario={scenario} query={query} onQuery={onQuery} amount={amount} />;
}

function PreviewReplay({
  scenario,
  query,
  onQuery,
  amount,
}: {
  scenario: Scenario;
  query: ReplayDraft;
  onQuery: (query: ReplayDraft) => void;
  amount: FormatAmount;
}) {
  const hidden = useAmountsHidden();
  const [draft, setDraft] = useState(query);
  const trade =
    scenario === "empty" || scenario === "error"
      ? undefined
      : replayTrades.find(
          (entry) =>
            entry.wallet === query.wallet &&
            entry.asset === query.asset &&
            (entry.wallet === "spot" || entry.positionSide === query.positionSide),
        );
  const eventTrade = query.to === latestDate ? trade : undefined;
  // 演示观察在样本区间内每日保存。成交只发生在最后一日，区间外的起点留空。
  const opening = trade && query.from >= startReplayDate ? trade.opening : null;
  const closing = trade && query.to >= startReplayDate ? (eventTrade ? trade.closing : trade.opening) : null;
  const change = closing === null ? null : (eventTrade?.change ?? 0);
  const difference =
    opening === null || closing === null || change === null ? null : closing - opening - change;
  const direction = query.wallet === "usdm" ? " · " + directionLabels[query.positionSide] : "";
  const messages = [];
  if (!trade || closing === null) messages.push("所选范围暂无持仓变动样本。");
  if (closing !== null && opening === null)
    messages.push("开始日期缺少起点观察，待核对差额留空。");

  function metric(value: number | null, signed = false) {
    return {
      value: value === null ? "—" : amount(value / 1000, 3, signed) + " " + trade?.base,
      tone: !hidden && signed && value
        ? (value > 0 ? "positive" : "negative") as "positive" | "negative"
        : undefined,
    };
  }

  const rows: ReplayEventRow[] = eventTrade
    ? [false, true].map((isFill) => {
        const { id, pair, side, ordered, change, base, price, fee } = eventTrade;
        const traded = Math.abs(change);
        return {
          key: id + (isFill ? "-fill" : "-order"),
          at: latestDate + (isFill ? "T13:40:15" : "T13:40:12") + "+08:00",
          event: isFill ? "成交" : "委托",
          isFill,
          symbol: pair,
          orderId: "ORD-" + latestDate.replaceAll("-", "") + "-" + id,
          direction: side === "buy" ? "买入" : "卖出",
          side: side === "buy" ? "BUY" : "SELL",
          quantity: amount((isFill ? traded : ordered) / 1000, 3) + " " + base,
          statusOrPrice: (isFill || ordered === traded ? "已成交" : "部分成交") + " / " + numberText(price, 2),
          fee: isFill ? amount(fee, 2) + " USDT（报价币）" : "—",
          delta: isFill ? amount(change / 1000, 3, true) + " " + base : "—",
          balance: isFill && opening !== null ? amount((opening + change) / 1000, 3) + " " + base : "—",
        };
      })
    : [];

  return (
    <div className="bf-replay">
      <ReplayForm
        title="主账号 · 持仓变动"
        today={latestDate}
        draft={draft}
        onChange={(next) =>
          setDraft(next.wallet === draft.wallet ? next : {
            ...next,
            asset: next.wallet === "spot" ? "BTC" : "BTCUSDT",
            positionSide: "LONG",
          })
        }
        onQuery={(next) => {
          setDraft(next);
          onQuery(next);
        }}
      />
      {scenario === "error" ? (
        <section className="panel padded collection-state" role="alert">
          <h2>持仓变动读取失败</h2>
          <p className="muted">请重新查询。</p>
        </section>
      ) : (
        <ReplayResultView
          key={[query.wallet, query.asset, query.positionSide, query.from, query.to].join("/")}
          title={query.asset + " 持仓核对" + direction}
          recordRange={`记录范围 ${query.from} 至 ${query.to}` +
            (closing !== null ? " · 观察时间 北京时间 " + (eventTrade ? observationTime : query.to + " 14:30") : "")}
          opening={metric(opening)}
          closing={metric(closing)}
          explainedChange={metric(change, true)}
          difference={metric(difference, true)}
          messages={messages}
          rows={rows}
          empty="所选范围暂无订单或成交记录"
        />
      )}
    </div>
  );
}
