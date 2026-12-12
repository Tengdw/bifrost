import palette from "../../ledger.module.css";

export const chartColors = [
  palette.primary,
  palette.chartAmber,
  palette.chartTeal,
  palette.chartViolet,
  palette.chartYellow,
  palette.chartBlue,
  palette.chartPink,
  palette.chartNavy,
];
export const otherChartColor = palette.chartOther;

const preferred = {
  symbol: ["USDC", "BTC", "NVDA", "USDT", "BNB", "GOOGL", "MU", "SNDK"],
  wallet: ["spot", "funding", "earn", "usdm", "trading"],
  category: ["other", "us_equity"],
};

// 先保留已知分组的颜色，再给其余分组分配空位，避免排名变化导致撞色。
export function distributionColors(
  keys: (string | null)[],
  mode: keyof typeof preferred,
) {
  const available = new Set(chartColors);
  const colors = keys.map((key) => {
    if (key === null) return otherChartColor;
    const color = chartColors[preferred[mode].indexOf(key)];
    return available.delete(color) ? color : null;
  });
  const spare = [...available];
  let extra = 0;
  return colors.map(
    (color) =>
      color ?? spare.shift() ?? `hsl(${(extra++ * 137 + 12) % 360} 58% 43%)`,
  );
}
