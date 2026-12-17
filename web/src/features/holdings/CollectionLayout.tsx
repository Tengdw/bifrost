import { useLayoutEffect, useRef } from "react";
import type { MouseEventHandler, ReactNode } from "react";
import { Button, Panel } from "../../shared/ui/components";
import "./collection.css";

export const collectionTabs = [
  { page: "holdings", label: "持仓明细" },
  { page: "prices", label: "价格明细" },
  { page: "positions", label: "合约仓位" },
  { page: "replay", label: "交易重放" },
] as const;

export type CollectionTab = (typeof collectionTabs)[number]["page"];

export function CollectionLayout({
  observation,
  tabs,
  activeTab,
  controls,
  onLinkClick,
  replayReturn,
  children,
}: {
  observation: ReactNode;
  tabs: ReadonlyArray<(typeof collectionTabs)[number] & { href: string }>;
  activeTab: CollectionTab;
  controls?: ReactNode;
  onLinkClick?: MouseEventHandler<HTMLAnchorElement>;
  replayReturn?: ReactNode;
  children: ReactNode;
}) {
  const activeLink = useRef<HTMLAnchorElement>(null);
  const previousTab = useRef(activeTab);
  useLayoutEffect(() => {
    if (previousTab.current !== activeTab) {
      activeLink.current?.focus({ preventScroll: true });
      previousTab.current = activeTab;
    }
  }, [activeTab]);
  return (
    <div className="collection-preview">
      <header>
        <h1>最新采集</h1>
        <p className="muted">观察时间：{observation}</p>
      </header>
      {controls}
      <nav className="collection-tabs" aria-label="最新采集视图">
        {tabs.map(({ page, label, href }) => (
          <a
            key={page}
            href={href}
            ref={page === activeTab ? activeLink : undefined}
            aria-current={page === activeTab ? "page" : undefined}
            onClick={onLinkClick}
          >
            {label}
          </a>
        ))}
      </nav>
      {activeTab === "replay" && replayReturn && (
        <div className="collection-replay-return">{replayReturn}</div>
      )}
      {children}
    </div>
  );
}

export function CollectionToolbar({
  label = "采集筛选",
  filters,
  canRead = true,
  canCollect,
  busy,
  onRead,
  onCollect,
  children,
}: {
  label?: string;
  filters: ReactNode;
  canRead?: boolean;
  canCollect: boolean;
  busy: boolean;
  onRead: () => void;
  onCollect: () => void;
  children?: ReactNode;
}) {
  return (
    <Panel className="collection-toolbar" aria-label={label}>
      <div className="between collection-toolbar-row">
        <div className="row collection-filters">{filters}</div>
        <div className="row collection-actions">
          <Button disabled={!canRead} onClick={onRead}>
            重新读取
          </Button>
          <Button
            variant="primary"
            disabled={!canCollect || busy}
            onClick={onCollect}
          >
            立即采集
          </Button>
        </div>
      </div>
      {children}
    </Panel>
  );
}

export function CollectionChip({
  children,
  tone = "neutral",
}: {
  children: ReactNode;
  tone?: "good" | "bad" | "info" | "neutral";
}) {
  return <span className={"collection-chip is-" + tone}>{children}</span>;
}

export function CollectionTable({
  title,
  columns,
  numeric,
  sorted,
  empty,
  children,
}: {
  title: string;
  columns: string[];
  numeric: number[];
  sorted?: { column: number; order: "ascending" | "descending" };
  empty: string;
  children: ReactNode[];
}) {
  return (
    <div
      className="table-scroll collection-table-scroll"
      tabIndex={0}
      role="region"
      aria-label={title}
    >
      <table>
        <thead>
          <tr>
            {columns.map((column, index) => (
              <th
                key={column}
                scope="col"
                aria-sort={sorted?.column === index ? sorted.order : undefined}
                className={
                  numeric.includes(index) ? "collection-number" : undefined
                }
              >
                {column}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {children.length ? (
            children
          ) : (
            <tr>
              <td
                colSpan={columns.length}
                className="muted collection-table-empty"
              >
                {empty}
              </td>
            </tr>
          )}
        </tbody>
      </table>
    </div>
  );
}
