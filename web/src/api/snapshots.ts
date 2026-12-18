import { z } from "zod";
import { equityFallback, equityQuoteSession } from "./equityQuote";
import { binanceScopes } from "../shared/accountScopes";
export const decimal = z.string().regex(/^-?[0-9]+(\.[0-9]+)?$/);
export const coverage = z.object({
  quality: z.string(),
  reasons: z.array(z.string()),
});
export const group = z.object({
  valueUsd: decimal.nullable(),
  pricedSubtotalUsd: decimal.nullable(),
  share: decimal.nullable(),
  coverage,
});
export type Group = z.infer<typeof group>;
export const wallet = z.string().min(1);
export const assetClass = z.string().min(1);
const optionalPositionAmount = z
  .union([decimal, z.literal("")])
  .nullish()
  .transform((amount) => amount || null);
const positionAmounts = z.object({
  symbol: z.string(),
  quantity: decimal,
  notional: optionalPositionAmount,
  quantityUnit: z.string().optional(),
});
const assetMetadata = z.object({
  instrumentId: z.string().nullish(),
  market: z.string().nullish(),
  quantityUnit: z.string().nullish(),
  quoteCurrency: z.string().nullish(),
  priceLocal: decimal.nullish(),
  usdExchangeRate: decimal.nullish(),
  fxSource: z.string().nullish(),
  fxPricedAt: z.string().nullish(),
});
const staleWallet = z.object({
  accountId: z.uuid(),
  wallet,
  batchId: z.uuid(),
  observedAt: z.string(),
  valueUsd: decimal.nullable(),
  reason: z.string().nullable(),
  items: z.array(
    assetMetadata.extend({
      asset: z.string(),
      assetClass,
      quantity: decimal,
      valueUsd: decimal.nullable(),
      itemKey: z.string(),
    }),
  ),
  positions: z.array(positionAmounts).default([]),
});
const overviewSchema = z.object({
  batchId: z.uuid(),
  asOf: z.iso.datetime({ offset: true }),
  observedAt: z.iso.datetime({ offset: true }).nullable().default(null),
  totalUsd: decimal.nullable(),
  pricedSubtotalUsd: decimal.nullable(),
  staleWallets: z.array(staleWallet).default([]),
  allocation: z.array(group.extend({ wallet })),
  accountRows: z
    .array(
      z.object({
        accountId: z.uuid(),
        provider: z.string().optional(),
        wallets: z.array(group.extend({ wallet })),
      }),
    )
    .default([]),
  assetClassAllocation: z.array(group.extend({ assetClass })),
  coverage,
});
const holdingSnapshot = z.object({
  state: z.string(),
  observedAt: z.string().optional(),
  quoteScope: z.string().optional(),
  reason: z.string().optional(),
});
const holdingValuationSource = z.object({
  observationId: z.string().optional(),
  marketAt: z.string().optional(),
  sourceSession: equityQuoteSession.optional(),
  equityFallback: equityFallback.optional(),
  state: z.string(),
  sourceAt: z.string().nullable(),
  targetAt: z.string().nullable(),
  quoteSource: z.string().optional(),
  quoteScope: z.string().optional(),
});
const holding = assetMetadata.extend({
  accountId: z.uuid(),
  provider: z.string().optional(),
  wallet,
  itemKey: z.string(),
  asset: z.string(),
  assetClass,
  underlyingSymbol: z.string().nullish(),
  quantity: decimal.nullable(),
  quantitySnapshot: holdingSnapshot.optional(),
  priceSnapshot: holdingSnapshot.optional(),
  batchMissingPriceReason: z.string().optional(),
  valuation: z
    .object({
      quantity: decimal.nullable(),
      priceUsd: decimal.nullable(),
      valueUsd: decimal.nullable(),
      quantitySource: holdingValuationSource,
      priceSource: holdingValuationSource,
    })
    .optional(),
  valueUsd: decimal.nullable(),
  observedAt: z.string().nullish(),
  mode: z.string().optional(),
  components: z.record(z.string(), z.string()).optional(),
  price: z
    .object({
      priceUsd: decimal,
      source: z.string(),
      pricedAt: z.string(),
      path: z.string(),
      tradingDay: z.string().optional(),
      sourceSession: equityQuoteSession.optional(),
      equityFallback: equityFallback.optional(),
      verifiedClose: z.boolean().optional(),
      bidPrice: decimal.nullish(),
      askPrice: decimal.nullish(),
    })
    .nullish(),
  coverage,
});
type Holding = z.infer<typeof holding>;
const pageSchema = z.object({
  overview: overviewSchema.omit({ staleWallets: true }).optional(),
  items: z.array(holding),
  targetAt: z.string().nullish(),
  quantitySnapshots: z
    .array(
      holdingSnapshot.extend({
        accountId: z.uuid(),
        wallet,
      }),
    )
    .default([]),
  nextCursor: z.string().nullable(),
});
export class RequestError extends Error {
  constructor(
    readonly status: number,
    readonly missingSnapshot: boolean,
    readonly code: string = "",
  ) {
    super("读取失败");
  }
}
export async function get<T>(
  path: string,
  signal: AbortSignal,
  schema: z.ZodType<T>,
  options?: Pick<RequestInit, "cache" | "credentials">,
): Promise<T> {
  const r = await fetch("/api/v1/" + path, { ...options, signal });
  if (!r.ok) {
    const problem = z
      .object({ code: z.string() })
      .safeParse(await r.json().catch(() => null));
    const code = problem.success ? problem.data.code : "";
    throw new RequestError(
      r.status,
      r.status === 404 &&
        path.startsWith("overview?") &&
        code === "no_snapshot",
      code,
    );
  }
  return schema.parse(await r.json());
}
export async function latest(signal: AbortSignal, accountIds: string[] = []) {
  const query = selection(accountIds);
  query.set("basis", "latest");
  const initialOverview = await get(
    "overview?" + query,
    signal,
    overviewSchema,
  );
  let overview = initialOverview;
  const items: Holding[] = [];
  const q = selection(accountIds);
  q.set("batchId", overview.batchId);
  q.set("snapshotStatus", "true");
  let targetAt: string | null | undefined;
  let quantitySnapshots: z.infer<typeof pageSchema>["quantitySnapshots"] = [];
  const restartDelays = [100, 200, 400];
  let restarts = 0;
  while (true) {
    try {
      const page = await get("holdings?" + q, signal, pageSchema);
      if (!q.has("cursor")) {
        overview = { ...initialOverview, ...page.overview };
        targetAt = page.targetAt;
        quantitySnapshots = page.quantitySnapshots;
      }
      items.push(...page.items);
      if (!page.nextCursor) break;
      q.set("cursor", page.nextCursor);
    } catch (error) {
      if (
        restarts >= restartDelays.length ||
        !q.has("cursor") ||
        !(error instanceof RequestError) ||
        error.status !== 409 ||
        error.code !== "holding_rows_changed"
      ) {
        throw error;
      }
      await waitForHoldingRestart(restartDelays[restarts++], signal);
      items.length = 0;
      q.delete("cursor");
    }
  }
  return { overview, items, targetAt, quantitySnapshots };
}

function waitForHoldingRestart(delay: number, signal: AbortSignal) {
  signal.throwIfAborted();
  return new Promise<void>((resolve, reject) => {
    const timer = setTimeout(() => {
      signal.removeEventListener("abort", abort);
      resolve();
    }, delay);
    function abort() {
      clearTimeout(timer);
      reject(signal.reason);
    }
    signal.addEventListener("abort", abort, { once: true });
  });
}

const accountFeatures = z.object({ tradeReplay: z.boolean() });
const provider = z.string().min(1);
const credentialField = z.enum(["apiKey", "apiSecret", "passphrase", "region"]);
export const okxRegions = ["global", "us", "eu"] as const;
export type OkxRegion = (typeof okxRegions)[number];
const accountProvider = z.object({
  provider,
  displayName: z.string(),
  wallets: z.array(wallet),
  credentialFields: z.array(credentialField),
  features: accountFeatures,
});
export type AccountProvider = z.infer<typeof accountProvider>;

const accountSchema = z
  .object({
    id: z.uuid(),
    alias: z.string(),
    exchange: provider.optional(),
    provider: provider.optional(),
    providerName: z.string().optional(),
    wallets: z.array(wallet).optional(),
    features: accountFeatures.optional(),
    enabledFrom: z.string(),
    disabledAt: z.string().nullable(),
  })
  .refine((account) => account.provider || account.exchange)
  .transform((account) => {
    const provider = account.provider ?? account.exchange!;
    return {
      ...account,
      provider,
      providerName:
        account.providerName ?? (provider === "binance" ? "币安" : provider),
      wallets: account.wallets ?? (provider === "binance" ? binanceScopes : []),
      features: account.features ?? { tradeReplay: provider === "binance" },
    };
  });
export type Account = z.infer<typeof accountSchema>;
export interface Credentials {
  apiKey: string;
  apiSecret: string;
  passphrase?: string;
  region?: OkxRegion;
}
export interface BindAccount extends Credentials {
  alias: string;
  provider?: string;
}
async function mutate<T>(
  path: string,
  method: string,
  body: unknown,
  schema: z.ZodType<T>,
): Promise<T> {
  const response = await fetch("/api/v1/" + path, {
    method,
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!response.ok) throw new RequestError(response.status, false);
  return schema.parse(await response.json());
}
export function accounts(signal: AbortSignal) {
  return get("accounts", signal, z.array(accountSchema));
}
export function accountProviders(signal: AbortSignal) {
  return get("accounts/providers", signal, z.array(accountProvider));
}
export function bindAccount(body: BindAccount) {
  return mutate("accounts", "POST", body, accountSchema);
}
export function renameAccount(id: string, alias: string) {
  return mutate("accounts/" + id, "PATCH", { alias }, accountSchema);
}
export function disableAccount(id: string) {
  return mutate("accounts/" + id, "PATCH", { enabled: false }, accountSchema);
}
export function rotateAccount(id: string, body: Credentials) {
  return mutate("accounts/" + id + "/credentials", "PUT", body, accountSchema);
}
const syncTask = z.object({
  batchId: z.uuid(),
  accountId: z.uuid(),
  wallet,
  requestPhase: z.enum(["queued", "requesting", "waiting"]).nullish(),
  retryCount: z.number().int().nonnegative().optional(),
  retryReason: z.string().nullish(),
  retryStage: z.string().nullish(),
  retryPage: z.number().int().positive().nullish(),
  nextRetryAt: z.iso.datetime({ offset: true }).nullish(),
});
const syncItem = syncTask.extend({
  targetAt: z.iso.datetime({ offset: true }).optional(),
  priceTargetAt: z.iso.datetime({ offset: true }).nullish(),
  state: z.enum(["started", "already_running"]),
});
const syncStatus = syncTask.extend({
  state: z.enum([
    "running",
    "succeeded",
    "partial",
    "failed",
    "interrupted",
    "skipped",
  ]),
  lastSuccessAt: z.string().nullable(),
  reason: z.string().nullable(),
  positionReason: z.string().optional(),
});
export type SyncStatus = z.infer<typeof syncStatus>;
export type Wallet = z.infer<typeof wallet>;
export function refresh(accountIds: string[], wallets?: Wallet[]) {
  return mutate(
    "refresh",
    "POST",
    { accountIds, ...(wallets ? { wallets } : {}) },
    z.array(syncItem),
  );
}
export function sync(batchId: string, signal: AbortSignal) {
  return get("sync/" + batchId, signal, z.array(syncStatus));
}
export function activeSync(signal: AbortSignal) {
  return get("sync/active", signal, z.array(syncStatus));
}
const position = positionAmounts.extend({
  accountId: z.uuid(),
  wallet: wallet.optional(),
  provider: provider.optional(),
  positionId: z.string().optional(),
  marginMode: z.string().optional(),
  side: z.string(),
  marginAsset: z.string(),
  entryPrice: optionalPositionAmount,
  markPrice: optionalPositionAmount,
  unrealized: optionalPositionAmount,
  observedAt: z.string(),
  mode: z.string().optional(),
});
export type Position = z.infer<typeof position>;
const positionCoverage = z.array(
  z.object({
    accountId: z.uuid(),
    provider: z.string(),
    wallet,
    quality: z.enum(["complete", "partial", "unavailable"]),
    reason: z.string().nullable(),
    observedAt: z.string().nullable(),
  }),
);
const positionPage = z.object({
  items: z.array(position),
  nextCursor: z.string().nullable(),
  positionCoverage: positionCoverage.optional(),
});
export async function positions(
  signal: AbortSignal,
  accountIds: string[],
  batchId: string,
) {
  const q = selection(accountIds);
  q.set("batchId", batchId);
  const items: Position[] = [];
  let coverage: z.infer<typeof positionCoverage> | undefined;
  do {
    const page = await get("positions?" + q, signal, positionPage);
    items.push(...page.items);
    coverage ??= page.positionCoverage;
    if (!page.nextCursor) break;
    q.set("cursor", page.nextCursor);
  } while (true);
  return { items, coverage };
}
export function selection(accountIds: string[]) {
  const q = new URLSearchParams();
  accountIds.forEach((id) => q.append("accountIds", id));
  return q;
}
