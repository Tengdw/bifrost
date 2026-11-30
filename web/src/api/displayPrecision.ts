import { z } from "zod";
import type { DisplayPrecision } from "../shared/displayPrecision";
import { get } from "./snapshots";

const code = z.string().min(1);
const digits = z.number().int().min(0).max(20);
const market = z.record(
  code,
  z.tuple([code, code, digits.nullable(), digits.nullable()]),
);
const base = {
  cashDigits: z.record(code, digits),
  holdingQuotePreference: z.array(code),
};
const binanceSchema = z.object({
  ...base,
  markets: z.object({ spot: market, usdm: market }),
});
const okxSchema = z.object({
  ...base,
  markets: z.record(code, market),
});

export function displayPrecision(
  provider: "binance" | "okx",
  signal: AbortSignal,
) {
  const schema: z.ZodType<DisplayPrecision> =
    provider === "okx" ? okxSchema : binanceSchema;
  return get("display-precision?exchange=" + provider, signal, schema, {
    cache: "no-store",
    credentials: "same-origin",
  });
}
