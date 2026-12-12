import type {
  ComponentPropsWithoutRef,
  MouseEventHandler,
  ReactNode,
} from "react";
import "../../ledger.module.css";
import "./components.css";

interface NavigationItem {
  href: string;
  label: string;
}

export function TopBar({
  items,
  activeHref,
  onLinkClick,
  end,
}: {
  items: readonly NavigationItem[];
  activeHref: string;
  onLinkClick?: MouseEventHandler<HTMLAnchorElement>;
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
      </div>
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
