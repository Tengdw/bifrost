import { useId, type FormEventHandler } from "react";
import { Button, Panel } from "./components";
import "./login-panel.css";

interface PasswordForm {
  onSubmit: FormEventHandler<HTMLFormElement>;
  usernameLabel?: string;
  submitLabel?: string;
  readOnlyValues?: { username: string; password: string };
}

interface LoginPanelProps {
  note?: string;
  error?: string;
  pending?: boolean;
  focusOnMount?: boolean;
  password?: PasswordForm;
  onPasskey?: () => void;
  switchMethod?: { label: string; onClick: () => void };
}

export function LoginPanel({
  note,
  error,
  pending = false,
  focusOnMount = false,
  password,
  onPasskey,
  switchMethod,
}: LoginPanelProps) {
  const titleId = useId();
  const noteId = useId();

  return (
    <div className="bf-login-layout">
      <Panel className="bf-login-panel" aria-labelledby={titleId}>
        <header>
          <h1 id={titleId}>登录工作区</h1>
          <p>只读资产账本工作区</p>
          {note && <p id={noteId}>{note}</p>}
        </header>
        {onPasskey && (
          <Button
            variant="primary"
            autoFocus={focusOnMount}
            disabled={pending}
            onClick={onPasskey}
          >
            使用 Passkey 登录
          </Button>
        )}
        {error && (
          <p className="bf-login-feedback bf-login-error" role="alert">
            {error}
          </p>
        )}
        {onPasskey && password && (
          <div className="bf-login-divider">或使用管理员账号与密码</div>
        )}
        {password && (
          <form
            aria-busy={pending}
            autoComplete={password.readOnlyValues ? "off" : undefined}
            onSubmit={password.onSubmit}
          >
            <label>
              {password.usernameLabel ?? "用户名"}
              <input
                name="username"
                required
                maxLength={64}
                autoComplete={password.readOnlyValues ? "off" : "username"}
                autoFocus={focusOnMount}
                readOnly={pending || Boolean(password.readOnlyValues)}
                defaultValue={password.readOnlyValues?.username}
                aria-describedby={note ? noteId : undefined}
              />
            </label>
            <label>
              密码
              <input
                name="password"
                type="password"
                required
                maxLength={1024}
                autoComplete={
                  password.readOnlyValues ? "off" : "current-password"
                }
                readOnly={pending || Boolean(password.readOnlyValues)}
                defaultValue={password.readOnlyValues?.password}
                aria-describedby={note ? noteId : undefined}
              />
            </label>
            <Button
              type="submit"
              variant={onPasskey ? "default" : "primary"}
              disabled={pending}
            >
              {password.submitLabel ?? "登录"}
            </Button>
          </form>
        )}
        {switchMethod && (
          <Button disabled={pending} onClick={switchMethod.onClick}>
            {switchMethod.label}
          </Button>
        )}
        {pending && (
          <p className="bf-login-feedback" role="status">
            正在验证身份…
          </p>
        )}
      </Panel>
    </div>
  );
}
