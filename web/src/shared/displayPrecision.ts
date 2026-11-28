export type Market = "spot" | "usdm";

export type MarketRule = [
  base: string,
  quote: string,
  quantityDigits: number | null,
  priceDigits: number | null,
];

export interface DisplayPrecision {
  cashDigits: Record<string, number>;
  holdingQuotePreference: string[];
  markets: Record<Market, Record<string, MarketRule>>;
}
