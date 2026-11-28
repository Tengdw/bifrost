import { z } from "zod";
import type { DisplayPrecision } from "../shared/displayPrecision";
import { get } from "./snapshots";

const code = z.string().min(1);
const digits = z.number().int().min(0).max(20);
const market = z.record(
  code,
  z.tuple([code, code, digits.nullable(), digits.nullable()]),
);
const schema: z.ZodType<DisplayPrecision> = z.object({
  cashDigits: z.record(code, digits),
  holdingQuotePreference: z.array(code),
  markets: z.object({ spot: market, usdm: market }),
});

export function binanceDisplayPrecision(signal: AbortSignal) {
  return get("display-precision?exchange=binance", signal, schema, {
    cache: "no-store",
    credentials: "same-origin",
  });
}
