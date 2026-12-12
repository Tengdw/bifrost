import { chartColors, otherChartColor } from "../../web/src/shared/ui/chartColors";

export { chartColors };
const symbols = ["BTC", "ETH", "USDT", "交易账户净权益", "MU", "BNB"];
const wallets = ["spot", "funding", "earn", "usdm", "trading"];

export function groupColor(key: string, bySymbol: boolean) {
  const index = (bySymbol ? symbols : wallets).indexOf(key);
  return chartColors[index] ?? otherChartColor;
}
