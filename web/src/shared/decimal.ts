function decimalParts(value: string) {
  const [whole, fraction = ""] = value.split(".");
  return { whole, fraction };
}

function scaleOf(value: string) {
  return decimalParts(value).fraction.length;
}

function scaled(value: string, scale: number) {
  const { whole, fraction } = decimalParts(value);
  return BigInt(whole + fraction.padEnd(scale, "0"));
}

// 对齐小数位后运算，保留 API 金额的完整精度。
export function compareDecimal(left: string, right: string) {
  const scale = Math.max(scaleOf(left), scaleOf(right));
  const difference = scaled(left, scale) - scaled(right, scale);
  return difference < 0n ? -1 : difference > 0n ? 1 : 0;
}

function formatScaled(value: bigint, scale: number) {
  if (scale === 0) return String(value);
  const digits = String(value < 0n ? -value : value).padStart(scale + 1, "0");
  return (
    (value < 0n ? "-" : "") +
    digits.slice(0, -scale) +
    "." +
    digits.slice(-scale)
  );
}

export function sumDecimals(values: string[]) {
  const scale = values.reduce((max, value) => Math.max(max, scaleOf(value)), 0);
  const total = values.reduce((acc, value) => acc + scaled(value, scale), 0n);
  return formatScaled(total, scale);
}

export function multiplyDecimals(left: string, right: string) {
  const leftScale = scaleOf(left);
  const rightScale = scaleOf(right);
  return formatScaled(
    scaled(left, leftScale) * scaled(right, rightScale),
    leftScale + rightScale,
  );
}

export function compareUsdDescending(
  left: string | null,
  right: string | null,
) {
  if (left === right) return 0;
  if (left === null) return 1;
  if (right === null) return -1;

  return compareDecimal(right, left);
}
