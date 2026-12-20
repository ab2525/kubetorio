import http from "node:http";
import { writeFileSync } from "node:fs";

const portFile = process.argv[2];
if (!portFile) {
  console.error("usage: credential-broker.mjs <port-file>");
  process.exit(2);
}

const accessKeyId = process.env.AWS_ACCESS_KEY_ID;
const secretAccessKey = process.env.AWS_SECRET_ACCESS_KEY;
const token = process.env.AWS_SESSION_TOKEN;
if (!accessKeyId || !secretAccessKey || !token) {
  console.error("broker credentials are incomplete");
  process.exit(2);
}

const credentials = {
  AccessKeyId: accessKeyId,
  SecretAccessKey: secretAccessKey,
  Token: token,
};
if (process.env.AWS_CREDENTIAL_EXPIRATION) {
  const expiration = new Date(process.env.AWS_CREDENTIAL_EXPIRATION);
  if (!Number.isNaN(expiration.getTime())) {
    credentials.Expiration = expiration.toISOString();
  }
}
const payload = JSON.stringify(credentials);

const server = http.createServer((request, response) => {
  const path = new URL(request.url || "/", "http://127.0.0.1").pathname;
  if (request.method !== "GET" || path !== "/credentials") {
    response.writeHead(404, { "cache-control": "no-store" });
    response.end();
    return;
  }
  response.writeHead(200, {
    "content-type": "application/json",
    "cache-control": "no-store",
    "content-length": Buffer.byteLength(payload),
  });
  response.end(payload);
});

server.on("error", (error) => {
  console.error(`broker failed: ${error.message}`);
  process.exit(1);
});

server.listen(0, "127.0.0.1", () => {
  try {
    writeFileSync(portFile, String(server.address().port), { mode: 0o644 });
  } catch (error) {
    console.error(`broker could not publish its port: ${error.message}`);
    process.exit(1);
  }
});

function stop() {
  server.close(() => process.exit(0));
  setTimeout(() => process.exit(0), 1000).unref();
}
process.on("SIGTERM", stop);
process.on("SIGINT", stop);
