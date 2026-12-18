import { compareUsdDescending } from "../../shared/decimal";
import { useId, useState } from "react";
import { orderedScopes, scopeLabel } from "../../shared/accountScopes";
import { useAmountsHidden } from "../../shared/amountPrivacy";
import { displayTime } from "../../shared/displayTime";
import { distributionColors } from "../../shared/ui/chartColors";
import { Button, Panel } from "../../shared/ui/components";
import { symbolAllocation } from "./allocation";
import { Chart } from "./Chart";
import type { ChartOption } from "./Chart";
import { numberClass, percent, useDashboardAmounts } from "./format";
import type {
  AccountCollection,
  AllocationGroup,
  Amount,
  Overview,
} from "./model";
import { OverviewDialog } from "./OverviewDialog";
import { ValuationAmount, ValuationDetails } from "./ValuationDetails";
import "./overview.css";

const modes = ["按标的", "按钱包", "按类别"] as const;
export function OverviewDistribution({
  overview,
  allAccountsExcluded = false,
  currencySymbol = true,
  expanded,
  onExpand,
}: {
  overview: Overview | null;
  allAccountsExcluded?: boolean;
  currencySymbol?: boolean;
  expanded: boolean;
  onExpand: () => void;
}) {
  const hidden = useAmountsHidden();
  const { usd, usdAmount } = useDashboardAmounts();
  const legendAmount = currencySymbol ? usd : usdAmount;
  const [mode, setMode] = useState<(typeof modes)[number]>("按标的");
  const [showAccounts, setShowAccounts] = useState(false);
  const modeId = useId();
  const otherId = useId();
  const symbols = symbolAllocation(overview);
  const bySymbol = mode === "按标的";
  const independent = overview?.independent;
  const pricedOnly = symbols.pricedOnly && (bySymbol || !!independent);
  const unknownValuation = independent && overview.pricedSubtotalUsd === null;
  const hasFallback = overview?.accounts.some(
    ({ collection }) => collection?.source === "fallback",
  );
  const groups: AllocationGroup[] = bySymbol
    ? symbols.groups
    : mode === "按类别"
      ? (independent?.classes ?? [])
      : (overview?.wallets ?? []);
  const colors = distributionColors(
    groups.map((group) =>
      group === symbols.other || group.share === null
        ? null
        : bySymbol
          ? group.name
          : group.key,
    ),
    bySymbol ? "symbol" : "wallet",
  );
  const entries = groups
    .map((group, index) => ({
      ...group,
      color: colors[index],
    }))
    .sort((a, b) =>
      compareUsdDescending(
        a.valueUsd ?? a.pricedSubtotalUsd ?? null,
        b.valueUsd ?? b.pricedSubtotalUsd ?? null,
      ),
    );
  const slices = entries.flatMap((entry) =>
    entry.share === null ? [] : [{ ...entry, share: entry.share }],
  );
  const hasNegative = entries.some(({ share, valueUsd, pricedSubtotalUsd }) =>
    [
      share,
      valueUsd ?? (independent ? (pricedSubtotalUsd ?? null) : null),
    ].some((value) => numberClass(value) === "negative"),
  );
  const drawable =
    !hasNegative &&
    (pricedOnly || slices.length === entries.length) &&
    slices.some(({ share }) => numberClass(share) === "positive");
  const empty = unknownValuation
    ? "—"
    : hasNegative
      ? "含负值，见分组明细"
      : !pricedOnly && overview?.totalUsd === null
        ? "占比待完整估值"
        : "暂无可绘制占比";
  const donut: ChartOption = {
    tooltip: {
      trigger: "item",
      renderMode: "richText",
      confine: true,
      formatter: (params) => {
        const slice =
          slices[
            Array.isArray(params) ? params[0]?.dataIndex : params.dataIndex
          ];
        return slice
          ? `${slice.name}\n${usd(slice.valueUsd ?? slice.pricedSubtotalUsd ?? null)} · ${percent(slice.share, 2, false)}`
          : "";
      },
    },
    series: [
      {
        type: "pie",
        radius: ["63%", "88%"],
        label: { show: false },
        itemStyle: { borderWidth: 1, borderColor: "#FFFFFF" },
        data: slices.map(({ key, name, share, color }) => ({
          id: key,
          name,
          value: Number(share),
          itemStyle: { color },
        })),
      },
    ],
  };

  return (
    <Panel as="article" padded className="bf-overview-distribution">
      <div className="bf-overview-between">
        <h2>资产分布</h2>
        <div
          className="bf-overview-segments"
          role="group"
          aria-label="资产分布分组"
        >
          {modes
            .filter((option) => option !== "按类别" || independent)
            .map((option) => (
              <label key={option}>
                <input
                  type="radio"
                  name={modeId}
                  checked={option === mode}
                  onChange={() => setMode(option)}
                />
                <span>{option}</span>
              </label>
            ))}
        </div>
      </div>
      {(pricedOnly || hasFallback || independent?.estimated) && (
        <p className="bf-overview-note">
          {pricedOnly && !unknownValuation && "按已估值范围"}
          {pricedOnly &&
            independent &&
            (unknownValuation ? "部分资产未计入" : " · 部分资产未计入")}
          {pricedOnly &&
            overview?.pricedSubtotalUsd != null &&
            ` · ${hasFallback || independent ? "小计" : "本批小计"} ${usd(overview.pricedSubtotalUsd)}`}
          {hasFallback && (pricedOnly ? " · 含上次估值" : "含上次估值")}
          {independent?.estimated && (pricedOnly ? " · 估算" : "估算")}
        </p>
      )}
      <div className="bf-overview-ring">
        {drawable ? (
          <>
            <Chart
              key={String(hidden)}
              option={donut}
              label={
                pricedOnly
                  ? independent
                    ? `${mode}的已估值范围占比`
                    : "按标的的已估值范围占比"
                  : `${mode}的美元估值占比`
              }
            />
            <div className="bf-overview-ring-total">
              <span>{pricedOnly ? "已估值范围" : "持仓总额"}</span>
              <strong>
                {usdAmount(
                  pricedOnly ? overview?.pricedSubtotalUsd : overview?.totalUsd,
                )}
              </strong>
              <span>USD</span>
            </div>
          </>
        ) : (
          <p className="ring-empty">
            {overview && !allAccountsExcluded ? empty : "—"}
          </p>
        )}
      </div>
      <ul
        className="bf-overview-legend"
        role="list"
        aria-label="分组金额与占比"
      >
        {entries.map(
          ({
            key,
            name,
            valueUsd,
            pricedSubtotalUsd,
            share,
            color,
            estimated,
          }) => {
            const other = bySymbol && key === symbols.other?.key;
            return (
              <li className="bf-overview-entry" key={key}>
                <i aria-hidden="true" style={{ backgroundColor: color }} />
                {other ? (
                  <Button
                    variant="link"
                    aria-expanded={expanded}
                    aria-controls={otherId}
                    onClick={onExpand}
                  >
                    其他
                  </Button>
                ) : (
                  <span>{name}</span>
                )}
                <b>
                  {independent ? (
                    <ValuationAmount
                      value={valueUsd}
                      subtotal={pricedSubtotalUsd}
                      estimated={estimated}
                      format={legendAmount}
                    />
                  ) : (
                    <AllocationAmount
                      value={valueUsd}
                      subtotal={bySymbol ? undefined : pricedSubtotalUsd}
                      format={legendAmount}
                    />
                  )}
                </b>
                <em>{percent(share, 2, false)}</em>
                {other && (
                  <ul
                    className="bf-overview-other"
                    role="list"
                    id={otherId}
                    hidden={!expanded}
                  >
                    {symbols.small.map((item) => (
                      <li className="bf-overview-entry" key={item.key}>
                        <span>{item.name}</span>
                        <b>
                          {legendAmount(item.valueUsd)}
                          {item.estimated && (
                            <small className="valuation-label">估算</small>
                          )}
                        </b>
                        <em>{percent(item.share, 2, false)}</em>
                      </li>
                    ))}
                  </ul>
                )}
              </li>
            );
          },
        )}
      </ul>
      {!allAccountsExcluded && (
        <div className="bf-overview-detail-link">
          <Button
            variant="link"
            aria-label={independent ? "查看账号与持仓明细" : "查看账号分布"}
            aria-haspopup="dialog"
            onClick={() => setShowAccounts(true)}
          >
            {independent ? "查看账号与持仓明细" : "查看账号明细"}
          </Button>
        </div>
      )}
      {showAccounts && (
        <OverviewDialog
          title={independent ? "账号与持仓明细 · USD" : "账号资产分布 · USD"}
          wide
          onClose={() => setShowAccounts(false)}
        >
          {independent ? (
            <ValuationDetails
              accounts={overview?.accounts ?? []}
              at={independent.asOf}
            />
          ) : (
            <AccountDetails accounts={overview?.accounts ?? []} />
          )}
        </OverviewDialog>
      )}
    </Panel>
  );
}

function AccountDetails({ accounts }: { accounts: Overview["accounts"] }) {
  const { usdAmount } = useDashboardAmounts();
  const scopes = orderedScopes(
    accounts.flatMap(({ wallets }) => wallets.map(({ key }) => key)),
  );
  const showProgress = accounts.some(({ collection }) => collection);

  if (!accounts.length) return <p className="bf-overview-note">暂无采集数据</p>;

  return (
    <div
      className="bf-overview-account-table"
      tabIndex={0}
      role="region"
      aria-label="各账号钱包明细"
    >
      <table>
        <thead>
          <tr>
            <th scope="col">账号</th>
            {showProgress && <th scope="col">本批更新</th>}
            {scopes.map((key) => (
              <th scope="col" className="amount" key={key}>
                {scopeLabel(key)}
              </th>
            ))}
            <th scope="col" className="amount">
              总值
            </th>
          </tr>
        </thead>
        <tbody>
          {accounts.map(({ id, name, wallets, totalUsd, collection }) => (
            <tr key={id}>
              <td>{name}</td>
              {showProgress && (
                <td>
                  {collection && <AccountUpdate collection={collection} />}
                </td>
              )}
              {scopes.map((key) => {
                const wallet = wallets.find((wallet) => wallet.key === key);
                return (
                  <td className="amount" key={key}>
                    <AllocationAmount
                      value={wallet?.valueUsd}
                      subtotal={wallet?.pricedSubtotalUsd}
                      format={usdAmount}
                    />
                  </td>
                );
              })}
              <td className="amount">
                <AllocationAmount
                  value={totalUsd}
                  subtotal={collection?.pricedSubtotalUsd}
                  format={usdAmount}
                />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function AllocationAmount({
  value,
  subtotal,
  format,
}: {
  value?: Amount;
  subtotal?: Amount;
  format: (value: Amount) => string;
}) {
  return (
    <>
      <span>{format(value ?? subtotal ?? null)}</span>
      {value == null && subtotal != null && (
        <small className="allocation-subtotal">已估值小计</small>
      )}
    </>
  );
}

function AccountUpdate({ collection }: { collection: AccountCollection }) {
  const {
    currentStatus,
    expectedWallets,
    observedWallets,
    source,
    sourceObservedAt,
  } = collection;
  const missing = orderedScopes(
    expectedWallets.filter((wallet) => !observedWallets.includes(wallet)),
  );
  const updated = expectedWallets.length - missing.length;
  const label =
    currentStatus === "complete"
      ? "已更新"
      : currentStatus === "unavailable"
        ? "未更新"
        : missing.length
          ? `部分更新 ${updated}/${expectedWallets.length}`
          : "已采集估值不全";
  return (
    <div className="account-collection" data-status={currentStatus}>
      <strong>{label}</strong>
      {missing.length > 0 && (
        <div className="account-collection-note">
          缺失钱包 {missing.map(scopeLabel).join("、")}
        </div>
      )}
      {source === "fallback" && sourceObservedAt && (
        <div className="account-collection-note">
          沿用估值{" "}
          <time dateTime={sourceObservedAt}>
            {displayTime(sourceObservedAt)}
          </time>
        </div>
      )}
    </div>
  );
}
