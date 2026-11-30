import fs from "node:fs";
import { createServer } from "node:http";
import path from "node:path";

// Seed before Electron starts: the renderer refreshes its default catalog on
// boot, before a spec can configure a provider through the real bridge.
export function seedNativeProvider(dataDir: string, apiUrl: string): void {
  const configDir = path.join(dataDir, "config");
  fs.mkdirSync(configDir, { recursive: true });
  fs.writeFileSync(
    path.join(configDir, "providers.json"),
    JSON.stringify({
      defaultProvider: "native-fixture",
      providers: [{ name: "native-fixture", apiUrl, apiType: "openai", model: "" }],
      workspace: "",
    }),
  );
}

// Specs without inference still need a local catalog for the startup refresh.
// The caller owns closing this server after Electron has stopped using it.
export async function startNativeCatalog(dataDir: string): Promise<() => Promise<void>> {
  const server = createServer((request, response) => {
    request.resume();
    if (request.method !== "GET" || request.url !== "/v1/models") {
      response.writeHead(404).end();
      return;
    }
    response.setHeader("Content-Type", "application/json");
    response.end(JSON.stringify({ data: [{ id: "native-fixture" }] }));
  });
  const close = async (): Promise<void> => {
    if (!server.listening) return;
    await new Promise<void>((resolve, reject) => {
      server.close((error) => (error ? reject(error) : resolve()));
      server.closeAllConnections();
    });
  };
  try {
    await new Promise<void>((resolve, reject) => {
      server.once("error", reject);
      server.listen(0, "127.0.0.1", () => {
        server.off("error", reject);
        resolve();
      });
    });
    const address = server.address();
    if (!address || typeof address === "string") throw new Error("Native catalog did not bind a TCP port");
    seedNativeProvider(dataDir, `http://127.0.0.1:${address.port}/v1`);
    return close;
  } catch (error) {
    await close();
    throw error;
  }
}
