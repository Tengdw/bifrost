import type { AllocationGroup, Overview } from "./model";
import {
  compareDecimal,
  compareUsdDescending,
  multiplyDecimals,
  sumDecimals,
} from "../../shared/decimal";

const smallShareLimit = "0.01";

export function symbolAllocation(
  overview: Pick<Overview, "symbols" | "totalUsd" | "pricedSubtotalUsd"> | null,
) {
  const pricedOnly = overview?.totalUsd === null;
  const basisUsd = pricedOnly ? overview.pricedSubtotalUsd : overview?.totalUsd;
  // 份额经 Go 除法舍入，折叠阈值直接比较同一估值范围的十进制金额。
  const smallValueLimit =
    basisUsd != null && compareDecimal(basisUsd, "0") > 0
      ? multiplyDecimals(basisUsd, smallShareLimit)
      : null;
  const groups: AllocationGroup[] = [];
  const small: AllocationGroup[] = [];
  const shares: string[] = [];
  const values: string[] = [];
  for (const symbol of overview?.symbols ?? []) {
    const group = pricedOnly
      ? {
          ...symbol,
          valueUsd: symbol.pricedSubtotalUsd,
          share: symbol.pricedShare,
        }
      : symbol;
    const { share, valueUsd } = group;
    if (
      valueUsd !== null &&
      share !== null &&
      smallValueLimit !== null &&
      compareDecimal(valueUsd, "0") >= 0 &&
      compareDecimal(valueUsd, smallValueLimit) < 0
    ) {
      small.push(group);
      shares.push(share);
      values.push(valueUsd);
    } else {
      groups.push(group);
    }
  }
  const other = small.length
    ? {
        key: "其他",
        estimated: small.some((entry) => entry.estimated),
        name: "其他",
        valueUsd: sumDecimals(values),
        share: sumDecimals(shares),
        coverage: {
          quality: small.some(({ coverage }) => coverage.quality !== "complete")
            ? "partial"
            : "complete",
          reasons: [
            ...new Set(small.flatMap(({ coverage }) => coverage.reasons)),
          ],
        },
      }
    : null;
  return {
    groups: other ? [...groups, other] : groups,
    other,
    small: small.sort((a, b) => compareUsdDescending(a.valueUsd, b.valueUsd)),
    pricedOnly,
  };
}
