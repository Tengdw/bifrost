import { displayTime } from "../../shared/displayTime";
import { useEffect, useRef, useState } from "react";
import { Panel } from "../../shared/ui/components";
import { replayDetail, replayOptions } from "../../api/replay";
import type {
  ReplayDetail,
  ReplayOptions,
  ReplayQuery,
} from "../../api/replay";
import { RequestError } from "../../api/snapshots";
import type { Account } from "../../api/snapshots";
import { useAmountFormatters } from "../../shared/AmountFormattersContext";
import {
  MASKED_AMOUNT,
  maskDiagnostic,
  useAmountsHidden,
} from "../../shared/amountPrivacy";
import { shanghaiDate, shiftDate } from "../dashboard/model";
import { directionLabels, ReplayForm } from "./ReplayForm";
import { ReplayResultView } from "./ReplayResultView";
import type { ReplayEventRow } from "./ReplayResultView";
import type { ReplayDraft } from "./ReplayForm";
import { replayInterval } from "./replayDates";

const sides: Record<string, string> = {
  BUY: "买入",
  SELL: "卖出",
  ...directionLabels,
};
const states = {
  pending: "未覆盖",
  collecting: "采集中",
  covered: "已读取",
  partial: "覆盖不完整",
};
const orderStates: Record<string, string> = {
  NEW: "已委托",
  PARTIALLY_FILLED: "部分成交",
  FILLED: "已成交",
  CANCELED: "已撤单",
  REJECTED: "已拒绝",
  EXPIRED: "已过期",
  EXPIRED_IN_MATCH: "撮合过期",
};

type TimelineEntry = { key: string } & (
  | {
      kind: "order";
      phase: "placed" | "opening" | "updated";
      at: string;
      data: ReplayDetail["orders"][number];
    }
  | { kind: "fill"; at: string; data: ReplayDetail["fills"][number] }
);

export function Replay({
  account,
  onUnauthorized,
  onClose,
}: {
  account: Account;
  onUnauthorized: () => void;
  onClose?: () => void;
}) {
  const today = shanghaiDate();
  const [draft, setDraft] = useState<ReplayDraft>(() => ({
    wallet: "spot",
    asset: "",
    positionSide: "BOTH",
    from: shiftDate(today, -6),
    to: today,
  }));
  const { wallet, from, to } = draft;
  const [catalog, setCatalog] = useState<{
    key: string;
    options: ReplayOptions;
  }>();
  const [failedCatalogKey, setFailedCatalogKey] = useState<string>();
  const [query, setQuery] = useState<ReplayQuery>();
  const [result, setResult] = useState<{
    query: ReplayQuery;
    data: ReplayDetail;
  }>();
  const [failure, setFailure] = useState<{
    query: ReplayQuery;
    message: string;
  }>();
  const heading = useRef<HTMLHeadingElement>(null);
  const catalogKey = [wallet, from, to].join("/");

  const isInline = Boolean(onClose);
  useEffect(() => {
    if (isInline) heading.current?.focus();
  }, [isInline]);

  useEffect(() => {
    const dates = replayInterval(from, to, today);
    if (!dates) return;
    const controller = new AbortController();
    replayOptions(controller.signal, account.id, wallet, dates)
      .then((options) => {
        if (!controller.signal.aborted) {
          setCatalog({ key: catalogKey, options });
          setFailedCatalogKey(undefined);
        }
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        if (error instanceof RequestError && error.status === 401)
          onUnauthorized();
        else setFailedCatalogKey(catalogKey);
      });
    return () => controller.abort();
  }, [account.id, wallet, from, to, today, catalogKey, onUnauthorized]);

  useEffect(() => {
    if (!query) return;
    const controller = new AbortController();
    replayDetail(controller.signal, query)
      .then((data) => {
        if (!controller.signal.aborted) setResult({ query, data });
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        if (error instanceof RequestError && error.status === 401)
          onUnauthorized();
        else
          setFailure({
            query,
            message:
              error instanceof RequestError &&
              error.code === "interval_too_large"
                ? "交易记录过多，请缩短时间段。"
                : "持仓变动读取失败，请重新查询。",
          });
      });
    return () => controller.abort();
  }, [query, onUnauthorized]);

  function submit(next: ReplayDraft) {
    const dates = replayInterval(next.from, next.to, today);
    if (!dates) return;
    setDraft(next);
    setQuery({
      accountId: account.id,
      wallet: next.wallet,
      asset: next.asset,
      positionSide: next.positionSide,
      ...dates,
    });
  }

  const options = catalog?.key === catalogKey ? catalog.options : undefined;
  const data = result?.query === query ? result?.data : undefined;
  const failureMessage =
    failure?.query === query ? failure?.message : undefined;
  const querying = Boolean(query && !data && !failureMessage);

  return (
    <div className="bf-replay" id={onClose ? "account-replay" : undefined}>
      <ReplayForm
        title={account.alias + " · 持仓变动"}
        today={today}
        draft={draft}
        assets={[...new Set(options?.assets.map(({ asset }) => asset))]}
        catalogFailed={failedCatalogKey === catalogKey}
        querying={querying}
        heading={isInline ? heading : undefined}
        onChange={(next) => {
          setDraft(next);
          setQuery(undefined);
        }}
        onQuery={submit}
        onClose={onClose}
      />
      {failureMessage && (
        <Panel padded className="bf-replay-card bf-replay-error" role="alert">
          {failureMessage}
        </Panel>
      )}
      {data && query && <ReplayResult data={data} query={query} />}
    </div>
  );
}

function ReplayResult({
  data,
  query,
}: {
  data: ReplayDetail;
  query: ReplayQuery;
}) {
  const amountsHidden = useAmountsHidden();
  const { assetAmount, marketPrice, marketQuantity } = useAmountFormatters();
  const { coverage } = data;
  const timeline = buildTimeline(data, query);

  function formatPositionQuantity(value: string | null | undefined) {
    if (amountsHidden && value != null) return MASKED_AMOUNT;
    return query.wallet === "spot"
      ? assetAmount(value, query.asset)
      : marketQuantity(value, query.asset, query.wallet);
  }

  function formatMovement(value: string | null) {
    const formatted = formatPositionQuantity(value);
    if (amountsHidden || !/[1-9]/.test(formatted)) return { value: formatted };
    const negative = formatted.startsWith("-");
    return {
      value: negative ? formatted : "+" + formatted,
      tone: negative ? ("negative" as const) : ("positive" as const),
    };
  }

  function formatTradeQuantity(value: string, symbol: string) {
    return amountsHidden
      ? MASKED_AMOUNT
      : marketQuantity(value, symbol, query.wallet);
  }

  const rows = timeline.map((row): ReplayEventRow => {
    const record = row.data;
    const direction = [sides[record.side] ?? record.side];
    if (record.positionSide)
      direction.push(directionLabels[record.positionSide]);
    const common = {
      key: row.key,
      at: row.at,
      symbol: record.symbol,
      direction: direction.join(" · "),
      side: record.side,
      quantity: formatTradeQuantity(record.quantity, record.symbol),
    };
    if (row.kind === "fill") {
      const { orderId, price, fee, feeAsset, delta, balanceAfter, symbol } =
        row.data;
      return {
        ...common,
        isFill: true,
        event: "成交",
        orderId,
        statusOrPrice: marketPrice(price, symbol, query.wallet),
        fee: amountsHidden
          ? MASKED_AMOUNT
          : assetAmount(fee, feeAsset) + " " + feeAsset,
        delta: formatPositionQuantity(delta),
        balance: formatPositionQuantity(balanceAfter),
      };
    }
    const { id, type, status, executedQuantity, symbol } = row.data;
    return {
      ...common,
      isFill: false,
      event: { opening: "起点时已挂单", placed: "下单", updated: "订单状态" }[
        row.phase
      ],
      orderId: id,
      statusOrPrice:
        row.phase === "placed"
          ? type
          : (orderStates[status] ?? status) +
            " · 已成交 " +
            formatTradeQuantity(executedQuantity, symbol),
      fee: "—",
      delta: "—",
      balance: "—",
    };
  });

  const complete = coverage.state === "covered";
  const messages = [];
  if (coverage.reason)
    messages.push(
      amountsHidden ? maskDiagnostic(coverage.reason) : coverage.reason,
    );
  if (complete && data.fills.length === 0)
    messages.push("所选时段没有已记录的成交。");
  if (!data.opening || !data.closing)
    messages.push("缺少起点或终点观察时，待核对差额留空。");
  messages.push("核对基于真实采集，差额可能来自充提、划转或尚未覆盖的交易。");

  const direction =
    query.wallet === "usdm" ? " · " + directionLabels[query.positionSide] : "";
  return (
    <ReplayResultView
      title={query.asset + " 持仓核对" + direction}
      recordRange={`记录范围 ${displayTime(coverage.startedAt)} 至 ${displayTime(coverage.through)}（北京时间）`}
      coverage={{ label: states[coverage.state], complete }}
      opening={{
        value: formatPositionQuantity(data.opening?.quantity),
        observedAt: data.opening?.observedAt,
      }}
      closing={{
        value: formatPositionQuantity(data.closing?.quantity),
        observedAt: data.closing?.observedAt,
      }}
      explainedChange={formatMovement(data.explainedChange)}
      difference={formatMovement(data.unexplainedDifference)}
      messages={messages}
      rows={rows}
      empty={
        complete
          ? "所选时段没有已记录的订单或成交"
          : "所选时段暂无可用的订单或成交"
      }
    />
  );
}

function buildTimeline(data: ReplayDetail, query: ReplayQuery) {
  const { coverage } = data;
  const timeline: TimelineEntry[] = [];
  const placements = new Set<string>();
  const orderVersions = new Map<string, number>();
  const from = Date.parse(query.from);
  const to = Date.parse(query.to);
  for (const order of data.orders) {
    const id = order.symbol + "/" + order.id;
    const version = [id, order.updatedAt, order.status].join("/");
    // 同一时间及状态可能有多份成交量快照，行键用序号区分以免暴露成交量。
    const ordinal = (orderVersions.get(version) ?? 0) + 1;
    orderVersions.set(version, ordinal);
    const key = version + "/" + ordinal;
    const created = Date.parse(order.createdAt);
    const updated = Date.parse(order.updatedAt);
    if (
      !order.preexisting &&
      created >= from &&
      created < to &&
      !placements.has(id)
    ) {
      timeline.push({
        key: "placed/" + key,
        kind: "order",
        at: order.createdAt,
        phase: "placed",
        data: order,
      });
      placements.add(id);
    }
    if (updated < from && order.preexisting) {
      timeline.push({
        key: "opening/" + key,
        kind: "order",
        at: coverage.startedAt ?? query.from,
        phase: "opening",
        data: order,
      });
    } else if (
      updated >= from &&
      updated < to &&
      (updated !== created || order.status !== "NEW")
    ) {
      timeline.push({
        key: "updated/" + key,
        kind: "order",
        at: order.updatedAt,
        phase: "updated",
        data: order,
      });
    }
  }
  for (const fill of data.fills)
    timeline.push({
      key: ["fill", fill.symbol, fill.id].join("/"),
      kind: "fill",
      at: fill.at,
      data: fill,
    });
  return timeline.sort(
    (left, right) => Date.parse(left.at) - Date.parse(right.at),
  );
}
