import type {
  ComponentPropsWithoutRef,
  MouseEventHandler,
  ReactNode,
} from "react";
import "../../ledger.module.css";
import "./components.css";
import "./select.css";

interface NavigationItem {
  href: string;
  label: string;
}

export function TopBar({
  items,
  activeHref,
  onLinkClick,
  onLogout,
  loggingOut = false,
  logoutFailed = false,
  end,
}: {
  items: readonly NavigationItem[];
  activeHref: string;
  onLinkClick?: MouseEventHandler<HTMLAnchorElement>;
  onLogout: () => void;
  loggingOut?: boolean;
  logoutFailed?: boolean;
  end?: ReactNode;
}) {
  return (
    <header className="bf-topbar">
      <div className="bf-topbar-inner">
        <nav aria-label="工作台导航">
          {items.map(({ href, label }) => (
            <a
              key={href}
              href={href}
              aria-current={href === activeHref ? "page" : undefined}
              onClick={onLinkClick}
            >
              {label}
            </a>
          ))}
        </nav>
        {end}
        <button
          type="button"
          className="bf-logout"
          aria-label={loggingOut ? "退出中…" : "退出登录"}
          disabled={loggingOut}
          onClick={onLogout}
        >
          {loggingOut ? (
            "退出中…"
          ) : (
            <>
              退出<span>登录</span>
            </>
          )}
        </button>
      </div>
      {logoutFailed && (
        <p className="bf-logout-error" role="alert">
          退出登录失败，请重试。
        </p>
      )}
    </header>
  );
}

interface PanelProps extends ComponentPropsWithoutRef<"section"> {
  as?: "section" | "article" | "div";
  padded?: boolean;
}

export function Panel({
  as: Tag = "section",
  padded = false,
  className = "",
  ...props
}: PanelProps) {
  return (
    <Tag
      {...props}
      className={`bf-ui-panel ${padded ? "bf-ui-padded" : ""} ${className}`.trim()}
    />
  );
}

interface ButtonProps extends ComponentPropsWithoutRef<"button"> {
  variant?: "default" | "primary" | "link";
}

export function Button({
  className = "",
  variant = "default",
  type = "button",
  ...props
}: ButtonProps) {
  return (
    <button
      {...props}
      type={type}
      className={`bf-ui-button ${className}`.trim()}
      data-variant={variant}
    />
  );
}

interface BadgeProps extends ComponentPropsWithoutRef<"span"> {
  tone?: "neutral" | "positive" | "negative";
}

export function Badge({
  className = "",
  tone = "neutral",
  ...props
}: BadgeProps) {
  return (
    <span
      {...props}
      className={`bf-ui-badge ${className}`.trim()}
      data-tone={tone}
    />
  );
}
