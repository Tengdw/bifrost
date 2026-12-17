import {
  MASKED_AMOUNT,
  maskDiagnostic,
  useAmountsHidden,
} from "../../shared/amountPrivacy";
import { displayTime } from "../../shared/displayTime";
import { numberClass } from "./format";
import type { Amount, Daily } from "./model";

export function OverviewReading({
  label,
  value,
  text,
  missing,
}: {
  label: string;
  value: Amount;
  text: string;
  missing?: string | null;
}) {
  const hidden = useAmountsHidden();
  return (
    <div className="period">
      <dt>{label}</dt>
      <dd>
        <strong
          className={text === MASKED_AMOUNT ? undefined : numberClass(value)}
        >
          {text}
        </strong>
        {value === null && missing && (
          <p className="overview-note">
            {hidden ? maskDiagnostic(missing) : missing}
          </p>
        )}
      </dd>
    </div>
  );
}

export function TodayStatus({ observedAt }: { observedAt: string | null }) {
  return (
    <span className="today-status">
      进行中
      {observedAt && (
        <>
          {" "}
          · <time dateTime={observedAt}>{displayTime(observedAt)}</time>
        </>
      )}
    </span>
  );
}

export function missingEquity(daily: Daily, inProgress: boolean) {
  if (daily.assetChangeUsd !== null) return null;
  if (daily.independentSnapshots) return daily.returnMissingReason;
  if (daily.newAccountIds?.length && daily.returnMissingReason)
    return daily.returnMissingReason;
  if (daily.closingUsd === null)
    return inProgress ? "今日权益不完整" : "日终权益不完整";
  if (daily.openingUsd === null) return "日初权益不完整";
  return null;
}

export function missingDailyReturn(daily: Daily, inProgress: boolean) {
  if (daily.pnlUsd !== null && daily.returnRate !== null) return null;
  return (
    missingEquity(daily, inProgress) ?? (daily.returnMissingReason || null)
  );
}
