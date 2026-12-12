import { useEffect, useId, useRef } from "react";
import type { ReactNode } from "react";
import { Button } from "../../shared/ui/components";

export function OverviewDialog({
  title,
  children,
  onClose,
  wide = false,
}: {
  title: ReactNode;
  children: ReactNode;
  onClose: () => void;
  wide?: boolean;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();

  useEffect(() => {
    dialog.current?.showModal();
  }, []);

  function close() {
    dialog.current?.close();
    onClose();
  }

  return (
    <dialog
      className={wide ? "bf-overview-dialog wide" : "bf-overview-dialog"}
      ref={dialog}
      aria-labelledby={titleId}
      onCancel={(event) => {
        event.preventDefault();
        close();
      }}
      onClick={(event) => {
        if (event.target === event.currentTarget) close();
      }}
    >
      <div className="bf-overview-dialog-content">
        <div className="bf-overview-between">
          <h2 id={titleId}>{title}</h2>
          <Button aria-label="Close" onClick={close}>
            关闭
          </Button>
        </div>
        {children}
      </div>
    </dialog>
  );
}
