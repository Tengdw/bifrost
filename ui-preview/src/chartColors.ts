export const chartColors = ["#3564C5", "#219B94", "#E6AA42", "#9074C8", "#7691CB"];
const symbols = ["BTC", "ETH", "USDT", "交易账户净权益", "MU", "BNB"];
const wallets = ["spot", "funding", "earn", "usdm", "trading"];

export function groupColor(key: string, bySymbol: boolean) {
  const index = (bySymbol ? symbols : wallets).indexOf(key);
  return chartColors[index] ?? "#A1A1AA";
}
