import { displayTime } from "../../shared/displayTime";
import { useEffect, useRef, useState, type FormEvent } from "react";
import "./auth.css";
import { LoginPanel } from "../../shared/ui/LoginPanel";
import { LoginSecurityPanel } from "../../shared/ui/LoginSecurityPanel";

const authPath = "/api/v1/auth";

class AuthError extends Error {
  constructor(readonly status: number) {
    super(String(status));
  }
}

async function request(
  path: string,
  method = "GET",
  body?: unknown,
  signal?: AbortSignal,
) {
  const response = await fetch(authPath + path, {
    method,
    signal,
    headers:
      body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!response.ok) throw new AuthError(response.status);
  return response;
}

function passkeySupported() {
  return (
    window.isSecureContext &&
    typeof PublicKeyCredential !== "undefined" &&
    typeof PublicKeyCredential.parseRequestOptionsFromJSON === "function" &&
    typeof PublicKeyCredential.parseCreationOptionsFromJSON === "function" &&
    typeof PublicKeyCredential.prototype.toJSON === "function"
  );
}

async function usePasskey() {
  const response = await request("/login/passkey/options", "POST");
  const options: { publicKey: PublicKeyCredentialRequestOptionsJSON } =
    await response.json();
  const publicKey = PublicKeyCredential.parseRequestOptionsFromJSON(
    options.publicKey,
  );
  const credential = await navigator.credentials.get({ publicKey });
  if (!(credential instanceof PublicKeyCredential))
    throw new Error("Missing passkey");
  await request("/login/passkey", "POST", credential.toJSON());
}

export function Login({ onLogin }: { onLogin: () => void }) {
  const supported = passkeySupported();
  const [method, setMethod] = useState<"password" | "passkey" | null>(null);
  const passwordForm = !supported || method === "password";
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const signingIn = useRef(false);

  function switchMethod() {
    setError("");
    setMethod(passwordForm ? "passkey" : "password");
  }

  async function signIn(run: () => Promise<unknown>, password: boolean) {
    if (signingIn.current) return;
    signingIn.current = true;
    setPending(true);
    setError("");
    try {
      await run();
      onLogin();
    } catch (e) {
      if (e instanceof AuthError && e.status === 429) {
        setError("尝试次数过多，请稍后再试。");
      } else if (!password) {
        const interrupted =
          e instanceof DOMException &&
          (e.name === "NotAllowedError" || e.name === "AbortError");
        setError(
          interrupted
            ? "Passkey 验证未完成，可能已取消或超时。可以重试或使用账号密码。"
            : "无法使用这把 Passkey 登录。可以重试或使用账号密码。",
        );
      } else {
        setError(
          e instanceof AuthError && e.status === 401
            ? "用户名或密码错误。"
            : "登录失败，请重试。",
        );
      }
    } finally {
      signingIn.current = false;
      setPending(false);
    }
  }

  function signInWithPassword(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const fields = new FormData(event.currentTarget);
    void signIn(
      () =>
        request("/login", "POST", {
          username: fields.get("username"),
          password: fields.get("password"),
        }),
      true,
    );
  }

  return (
    <LoginPanel
      error={error}
      pending={pending}
      focusOnMount={method !== null}
      note={
        supported ? undefined : "此浏览器无法使用 Passkey，请使用账号密码。"
      }
      password={passwordForm ? { onSubmit: signInWithPassword } : undefined}
      onPasskey={
        passwordForm ? undefined : () => void signIn(usePasskey, false)
      }
      switchMethod={
        supported
          ? {
              label: passwordForm ? "返回 Passkey 登录" : "使用账号密码",
              onClick: switchMethod,
            }
          : undefined
      }
    />
  );
}

interface Passkey {
  id: string;
  createdAt: string;
  lastUsedAt: string | null;
}

async function createPasskey(signal: AbortSignal) {
  const response = await request(
    "/passkeys/options",
    "POST",
    undefined,
    signal,
  );
  const options: { publicKey: PublicKeyCredentialCreationOptionsJSON } =
    await response.json();
  const publicKey = PublicKeyCredential.parseCreationOptionsFromJSON(
    options.publicKey,
  );
  const created = await navigator.credentials.create({ publicKey, signal });
  if (!(created instanceof PublicKeyCredential))
    throw new Error("Missing passkey");
  await request("/passkeys", "POST", created.toJSON(), signal);
}

export async function logout() {
  try {
    await request("/logout", "POST");
  } catch (error) {
    if (!(error instanceof AuthError && error.status === 401)) throw error;
  }
}

export function LoginSecurity({
  onUnauthorized,
  onLogout,
  loggingOut,
}: {
  onUnauthorized: () => void;
  onLogout: () => void;
  loggingOut: boolean;
}) {
  const supported = passkeySupported();
  const [items, setItems] = useState<Passkey[] | null>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [readError, setReadError] = useState(false);
  const [revision, setRevision] = useState(0);
  const lifetime = useRef<AbortController | null>(null);
  const updating = useRef(false);

  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    return () => controller.abort();
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    request("/passkeys", "GET", undefined, controller.signal)
      .then(async (response) => {
        const data: Passkey[] = await response.json();
        if (!controller.signal.aborted) {
          setItems(data);
          setReadError(false);
        }
      })
      .catch((e) => {
        if (controller.signal.aborted) return;
        if (e instanceof AuthError && e.status === 401) onUnauthorized();
        else setReadError(true);
      });
    return () => controller.abort();
  }, [revision, onUnauthorized]);

  async function update(run: (signal: AbortSignal) => Promise<unknown>) {
    const signal = lifetime.current?.signal;
    if (!signal || signal.aborted || updating.current) return false;
    updating.current = true;
    setPending(true);
    setError("");
    try {
      await run(signal);
      if (!signal.aborted) {
        setItems(null);
        setReadError(false);
        setRevision((value) => value + 1);
      }
      return true;
    } catch (e) {
      if (signal.aborted) return false;
      if (e instanceof AuthError && e.status === 401) {
        onUnauthorized();
      } else if (e instanceof AuthError && e.status === 428) {
        setError("请退出并重新登录，再修改 Passkey。");
      } else if (e instanceof AuthError && e.status === 409) {
        setError("这把 Passkey 已绑定，或已达到绑定上限。");
      } else {
        setError("操作未能完成，请重试。");
      }
      return false;
    } finally {
      updating.current = false;
      if (!signal.aborted) setPending(false);
    }
  }

  return (
    <LoginSecurityPanel
      items={
        items?.map((item) => ({
          id: item.id,
          name: "Passkey",
          addedOn: displayTime(item.createdAt),
          lastUsedAt: item.lastUsedAt ? displayTime(item.lastUsedAt) : null,
        })) ?? null
      }
      error={error}
      pending={pending}
      readError={readError}
      onRetry={() => {
        setReadError(false);
        setRevision((value) => value + 1);
      }}
      onAdd={supported ? () => void update(createPasskey) : undefined}
      onRemove={(id) =>
        update((signal) =>
          request(
            "/passkeys/" + encodeURIComponent(id),
            "DELETE",
            undefined,
            signal,
          ),
        )
      }
      onLogout={onLogout}
      loggingOut={loggingOut}
    />
  );
}
