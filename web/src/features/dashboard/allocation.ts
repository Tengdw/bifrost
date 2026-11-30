import type { AllocationGroup } from "./model";
import { compareDecimal, sumDecimals } from "../../shared/decimal";

export function symbolAllocation(symbols: AllocationGroup[]) {
  const groups: AllocationGroup[] = [];
  const small: AllocationGroup[] = [];
  const shares: string[] = [];
  const values: string[] = [];
  for (const group of symbols) {
    const { share, valueUsd } = group;
    if (
      share !== null &&
      valueUsd !== null &&
      compareDecimal(share, "0") >= 0 &&
      compareDecimal(share, "0.01") < 0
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
        name: "其他",
        valueUsd: sumDecimals(values),
        share: sumDecimals(shares),
        coverage: { quality: "complete", reasons: [] },
      }
    : null;
  return { groups: other ? [...groups, other] : groups, other, small };
}
