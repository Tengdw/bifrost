import { useEffect, useState } from "react";
import {
  readCollectionDiagnostics,
  type CollectionDiagnostics,
} from "../../api/collectionDiagnostics";
import { RequestError, type Account } from "../../api/snapshots";
import { accountLabel } from "../../shared/accountScopes";
import { CollectionDiagnosticsPanel } from "./CollectionDiagnostics";

export function LiveCollectionDiagnostics({
  accounts,
  selected,
  revision,
  onUnauthorized,
}: {
  accounts: Account[];
  selected: readonly string[];
  revision: number;
  onUnauthorized: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [data, setData] = useState<CollectionDiagnostics>();
  const [error, setError] = useState(false);
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    const { signal } = controller;
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const next = await readCollectionDiagnostics(signal);
        if (signal.aborted) return;
        setData(next);
        setError(false);
      } catch (err) {
        if (signal.aborted) return;
        if (err instanceof RequestError && err.status === 401) {
          onUnauthorized();
          return;
        }
        setError(true);
      }
      timer = setTimeout(() => void read(), 3000);
    }
    void read();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [open, revision, onUnauthorized]);
  const names = new Map(accounts.map((item) => [item.id, accountLabel(item)]));
  return (
    <CollectionDiagnosticsPanel
      data={data}
      error={error}
      accountLabel={(id) => names.get(id) ?? id}
      selected={selected}
      onOpenChange={setOpen}
    />
  );
}
