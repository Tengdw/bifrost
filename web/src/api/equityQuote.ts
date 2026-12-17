import { z } from "zod";

export const equityQuoteSession = z.enum([
  "regular",
  "pre_market",
  "post_market",
  "overnight",
]);
export const equityFallback = z.enum(["market_closed", "session_no_trades"]);
