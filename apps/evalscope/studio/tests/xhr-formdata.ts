// jsdom's XMLHttpRequest hands a FormData body to msw as the string "[object FormData]", so
// multipart uploads (`uploadFiles` in src/api/client.ts) never reach a handler's request.formData().
// `installXhrFormData()` wraps the (msw-patched) global XMLHttpRequest so a FormData body is serialised into a
// real multipart body with a boundary header first; mock handlers then see what a browser would send.
// It also lets `request.formData()` parse file parts: undici builds them with the global `File`, which
// is jsdom's class here and is rejected by undici's own FormData (assertion failure), so the node:buffer
// File is swapped in for the duration of the parse.
// Call it at the top level of a test file that uploads files (it registers beforeAll/afterAll hooks, which
// run after tests/setup.ts has started the msw server).
import { File as NodeFile } from "node:buffer";
import { afterAll, beforeAll } from "vitest";

function readBytes(blob: Blob): Promise<Uint8Array> {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onerror = () => reject(r.error);
    r.onload = () => resolve(new Uint8Array(r.result as ArrayBuffer));
    r.readAsArrayBuffer(blob);
  });
}

async function serialize(fd: FormData): Promise<{ bytes: Uint8Array; contentType: string }> {
  const boundary = `----vitest${Math.random().toString(16).slice(2)}`;
  const enc = new TextEncoder();
  const ordered: Uint8Array[] = [];
  const entries: [string, FormDataEntryValue][] = [];
  fd.forEach((value, name) => entries.push([name, value]));
  for (const [name, value] of entries) {
    if (typeof value === "string") {
      ordered.push(enc.encode(`--${boundary}\r\nContent-Disposition: form-data; name="${name}"\r\n\r\n${value}\r\n`));
    } else {
      ordered.push(
        enc.encode(
          `--${boundary}\r\nContent-Disposition: form-data; name="${name}"; filename="${value.name}"\r\n` +
            `Content-Type: ${value.type || "application/octet-stream"}\r\n\r\n`,
        ),
        await readBytes(value),
        enc.encode("\r\n"),
      );
    }
  }
  ordered.push(enc.encode(`--${boundary}--\r\n`));
  const total = ordered.reduce((n, p) => n + p.length, 0);
  const bytes = new Uint8Array(total);
  let off = 0;
  for (const p of ordered) {
    bytes.set(p, off);
    off += p.length;
  }
  return { bytes, contentType: `multipart/form-data; boundary=${boundary}` };
}

function setGlobal(value: typeof XMLHttpRequest) {
  Object.defineProperty(globalThis, "XMLHttpRequest", { configurable: true, writable: true, value });
}

type FormDataFn = () => Promise<FormData>;

export function installXhrFormData() {
  let original: typeof XMLHttpRequest | null = null;
  let proto: { formData: FormDataFn } | null = null;
  let originalFormData: FormDataFn | null = null;
  beforeAll(() => {
    // The patched Request in tests/setup.ts extends undici's; patch where `formData` actually lives.
    let p = Object.getPrototypeOf(globalThis.Request.prototype) as { formData?: FormDataFn };
    if (!Object.prototype.hasOwnProperty.call(p, "formData")) p = globalThis.Request.prototype as unknown as typeof p;
    proto = p as { formData: FormDataFn };
    originalFormData = proto.formData;
    const parse = originalFormData;
    proto.formData = async function formData(this: Request) {
      const saved = globalThis.File;
      globalThis.File = NodeFile as unknown as typeof File;
      try {
        return await parse.call(this);
      } finally {
        globalThis.File = saved;
      }
    };
    original = globalThis.XMLHttpRequest;
    const Base = original;
    const wrapped = new Proxy(Base, {
      construct(target, args) {
        const xhr = Reflect.construct(target, args) as XMLHttpRequest;
        return new Proxy(xhr, {
          get(t, prop) {
            if (prop === "send") {
              return (body?: Document | XMLHttpRequestBodyInit | null) => {
                if (body instanceof FormData) {
                  void serialize(body).then(({ bytes, contentType }) => {
                    t.setRequestHeader("Content-Type", contentType);
                    t.send(bytes);
                  });
                } else {
                  t.send(body);
                }
              };
            }
            const v = Reflect.get(t, prop) as unknown;
            return typeof v === "function" ? (v as (...a: unknown[]) => unknown).bind(t) : v;
          },
          set(t, prop, value) {
            (t as unknown as Record<string | symbol, unknown>)[prop] = value;
            return true;
          },
        });
      },
    });
    setGlobal(wrapped);
  });
  afterAll(() => {
    if (original) setGlobal(original);
    if (proto && originalFormData) proto.formData = originalFormData;
  });
}
