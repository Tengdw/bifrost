import { useEffect, useState } from "react";
import { Alert, Table } from "antd";
import { positions } from "../../api/snapshots";
import type { Account, Position } from "../../api/snapshots";
import { useProviderAmountFormatters } from "../../shared/AmountFormattersContext";
import { accountLabel, scopeLabel } from "../../shared/accountScopes";
import {
  MASKED_AMOUNT,
  maskDiagnostic,
  useAmountsHidden,
} from "../../shared/amountPrivacy";

const positionSides: Record<string, string> = {
  long: "多仓",
  short: "空仓",
  net: "净仓",
};

const marginModes: Record<string, string> = {
  cross: "全仓",
  isolated: "逐仓",
};

export interface PositionCoverageGap {
  accountId: string;
  wallet: string;
  reason: string | null;
}

export function Positions({
  accountIds,
  accountNames,
  batchId,
  complete,
  unobservedScopes,
  uncollectedAccountIds,
}: {
  accountIds: string[];
  accountNames: Account[];
  batchId: string;
  complete: boolean;
  unobservedScopes: PositionCoverageGap[];
  uncollectedAccountIds: ReadonlySet<string>;
}) {
  const amountsHidden = useAmountsHidden();
  const formats = useProviderAmountFormatters();
  const [data, setData] = useState<Awaited<ReturnType<typeof positions>>>();
  const [failed, setFailed] = useState(false);
  const [loading, setLoading] = useState(true);
  const accounts = new Map(
    accountNames.map((account) => [account.id, account]),
  );
  const renderAccount = (id: string) => {
    const account = accounts.get(id);
    return account ? accountLabel(account) : id;
  };
  const rows = data?.items ?? [];
  const reportedScopes = new Set(
    data?.coverage?.map(({ accountId, wallet }) => accountId + "/" + wallet),
  );
  const positionGaps = data
    ? [
        ...(data.coverage?.filter(({ quality }) => quality !== "complete") ??
          []),
        ...unobservedScopes.filter(
          ({ accountId, wallet }) =>
            !reportedScopes.has(accountId + "/" + wallet),
        ),
      ]
    : [];
  const problems = positionGaps.filter(
    ({ accountId }) => !uncollectedAccountIds.has(accountId),
  );
  const confirmed =
    positionGaps.length === 0 && (data?.coverage !== undefined || complete);
  const onlyUncollectedGaps =
    problems.length === 0 &&
    (positionGaps.length > 0 ||
      (data?.coverage === undefined && uncollectedAccountIds.size > 0));
  const provider = (row: Position) =>
    row.provider ??
    accounts.get(row.accountId)?.provider ??
    (row.wallet === "trading" || row.positionId ? "okx" : "binance");
  useEffect(() => {
    const c = new AbortController();
    setFailed(false);
    setLoading(true);
    setData(undefined);
    positions(c.signal, accountIds, batchId)
      .then((data) => {
        if (!c.signal.aborted) {
          setData(data);
          setLoading(false);
        }
      })
      .catch(() => {
        if (!c.signal.aborted) {
          setFailed(true);
          setLoading(false);
        }
      });
    return () => c.abort();
  }, [accountIds.join(","), batchId]);
  return (
    <section className="bf-panel" aria-labelledby="positions-title">
      <div className="bf-panel-heading">
        <div>
          <h2 id="positions-title">合约仓位</h2>
          <p>仓位名义价值单列，不计入组合权益。</p>
        </div>
      </div>
      {problems.map(({ accountId, wallet, reason }) => (
        <Alert
          key={accountId + "/" + wallet}
          type="warning"
          message={[
            renderAccount(accountId),
            scopeLabel(wallet),
            (amountsHidden && reason ? maskDiagnostic(reason) : reason) ||
              "仓位明细不完整",
          ].join(" · ")}
        />
      ))}
      {failed ? (
        <Alert type="error" message="仓位读取失败" />
      ) : (
        <Table
          size="small"
          rowKey={(row) =>
            [
              row.accountId,
              row.wallet,
              row.symbol,
              row.side,
              row.positionId,
            ].join("/")
          }
          dataSource={rows}
          loading={loading}
          scroll={{ x: 650 }}
          pagination={false}
          locale={{
            emptyText: confirmed
              ? "没有合约仓位"
              : onlyUncollectedGaps
                ? "本批暂无可展示的合约仓位"
                : "本批未确认合约仓位，请核对钱包状态",
          }}
          columns={[
            {
              title: "账号",
              dataIndex: "accountId",
              render: renderAccount,
            },
            { title: "合约", dataIndex: "symbol" },
            {
              title: "方向",
              dataIndex: "side",
              render: (side: string) => positionSides[side] ?? side,
            },
            { title: "账户模式", dataIndex: "mode" },
            ...(rows.some(({ marginMode }) => marginMode)
              ? [
                  {
                    title: "保证金模式",
                    dataIndex: "marginMode",
                    render: (mode?: string) =>
                      mode ? (marginModes[mode] ?? mode) : "—",
                  },
                ]
              : []),
            {
              title: "数量",
              dataIndex: "quantity",
              align: "right",
              render: (_, row) => {
                if (amountsHidden) return MASKED_AMOUNT;
                const id = provider(row);
                const format = formats(id);
                return id === "binance"
                  ? format.marketQuantity(row.quantity, row.symbol, "usdm")
                  : format.positionQuantity(
                      row.quantity,
                      row.symbol,
                      row.quantityUnit,
                    );
              },
            },
            { title: "保证金币", dataIndex: "marginAsset" },
            {
              title: "未实现盈亏",
              dataIndex: "unrealized",
              align: "right",
              render: (_, row) =>
                amountsHidden && row.unrealized !== null
                  ? MASKED_AMOUNT
                  : formats(provider(row)).assetAmount(
                      row.unrealized,
                      row.marginAsset,
                    ),
            },
            {
              title: "名义价值",
              dataIndex: "notional",
              align: "right",
              render: (_, row) => {
                if (amountsHidden && row.notional !== null)
                  return MASKED_AMOUNT;
                const id = provider(row);
                const format = formats(id);
                return id === "okx"
                  ? row.notional === null
                    ? "—"
                    : format.assetAmount(row.notional, "USD") + " USD"
                  : format.marketQuoteAmount(row.notional, row.symbol, "usdm");
              },
            },
          ]}
        />
      )}
    </section>
  );
}
