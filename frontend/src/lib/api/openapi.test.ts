// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import {
  buildExample,
  buildTree,
  decodeRef,
  findTreeNode,
  matchesEndpointQuery,
  primaryResponse,
  resolveSchema,
  responseContents,
  schemaTypeLabel,
} from "./openapi";

const document = {
  openapi: "3.1.0",
  info: { title: "test", version: "1.0.0" },
  paths: {},
  components: {
    schemas: {
      AccessConfig: {
        type: "object",
        required: ["auth"],
        properties: {
          auth: { $ref: "#/components/schemas/AuthConfig" },
          idle_timeout: { $ref: "#/components/schemas/IdleTimeout" },
        },
      },
      AuthConfig: {
        type: "object",
        required: ["trusted_proxies"],
        properties: {
          trusted_proxies: { type: "array", items: { type: "string" } },
          require_identity: { type: "boolean" },
        },
      },
      IdleTimeout: { type: "string", enum: ["1m", "5m"] },
    },
  },
};

test("decodeRef returns the component name", () => {
  expect(decodeRef("#/components/schemas/AccessConfig")).toBe("AccessConfig");
});

test("resolveSchema resolves refs and flattens allOf", () => {
  const resolved = resolveSchema(document, {
    allOf: [{ $ref: "#/components/schemas/AuthConfig" }, { type: "object", properties: { extra: { type: "string" } } }],
  });
  expect(resolved.type).toBe("object");
  expect(resolved.properties.trusted_proxies).toEqual({ type: "array", items: { type: "string" } });
  expect(resolved.properties.extra).toEqual({ type: "string" });
});

test("buildExample resolves nested refs, arrays and enums", () => {
  const example = buildExample(document, { $ref: "#/components/schemas/AccessConfig" });
  expect(example).toEqual({
    auth: {
      trusted_proxies: ["string"],
      require_identity: true,
    },
    idle_timeout: "1m",
  });
});

test("buildExample stops at recursive refs", () => {
  const recursive = {
    ...document,
    components: {
      schemas: {
        Node: {
          type: "object",
          properties: {
            children: { type: "array", items: { $ref: "#/components/schemas/Node" } },
          },
        },
      },
    },
  };
  const example = buildExample(recursive, { $ref: "#/components/schemas/Node" });
  expect(example).toEqual({ children: [] });
});

test("buildExample prefers schema examples over placeholder values", () => {
  const example = buildExample(document, {
    type: "object",
    properties: {
      id: { type: "string", example: "n-1" },
      props: { type: "object", example: { text: "Sign in" } },
    },
  });
  expect(example).toEqual({ id: "n-1", props: { text: "Sign in" } });
});

test("schemaTypeLabel renders arrays, maps and oneOf", () => {
  expect(schemaTypeLabel(document, { type: "array", items: { type: "string" } })).toBe("string[]");
  expect(schemaTypeLabel(document, { type: "object", additionalProperties: { type: "string" } })).toBe(
    "map[string]string",
  );
  expect(
    schemaTypeLabel(document, {
      oneOf: [{ type: "string" }, { type: "integer" }],
    }),
  ).toBe("string | integer");
});

test("primaryResponse prefers the lowest 2xx status", () => {
  const [code] = primaryResponse({
    "500": { description: "error" },
    "201": { description: "created" },
    "200": { description: "ok" },
  });
  expect(code).toBe("200");
});

test("buildTree adds endpoint leaves under their directory", () => {
  const tree = buildTree([
    { method: "get", path: "/api/v1/settings/access" },
    { method: "put", path: "/api/v1/settings/access" },
    { method: "get", path: "/api/v1/settings/market" },
  ]);
  const settings = findTreeNode(tree, "/api/v1/settings");
  expect(settings?.leaves.map((leaf) => `${leaf.name}:${leaf.methods.join(",")}`)).toEqual([
    "access:get,put",
    "market:get",
  ]);
  expect(settings?.endpoints).toHaveLength(3);
  expect(findTreeNode(tree, "/api/v1")?.endpoints).toHaveLength(3);
});

test("buildTree groups leaf methods and merges folder endpoints into one row", () => {
  const tree = buildTree([
    { method: "get", path: "/api/v1/devices/:device_id/apps" },
    { method: "post", path: "/api/v1/devices/:device_id/apps" },
    { method: "get", path: "/api/v1/devices/:device_id/apps/current" },
    { method: "put", path: "/api/v1/devices/:device_id/clipboard" },
    { method: "get", path: "/api/v1/devices/:device_id/clipboard" },
  ]);
  const deviceId = findTreeNode(tree, "/api/v1/devices/:device_id");
  expect(deviceId?.leaves.map((leaf) => `${leaf.name}:${leaf.methods.join(",")}`)).toEqual(["clipboard:get,put"]);
  expect(deviceId?.leaves[0].method).toBe("get");
  expect(deviceId?.leaves[0].path).toBe("/api/v1/devices/:device_id/clipboard");

  // A path that is both an endpoint and a prefix of longer routes becomes one
  // folder row carrying the methods instead of also duplicating it as a leaf.
  const apps = findTreeNode(tree, "/api/v1/devices/:device_id/apps");
  expect(apps?.methods).toEqual(["get", "post"]);
  expect(apps?.leaves.map((leaf) => leaf.name)).toEqual(["current"]);

  // Directories without same-segment collisions keep one leaf per endpoint.
  const configTree = buildTree([
    { method: "get", path: "/api/v1/server/config" },
    { method: "get", path: "/api/v1/me" },
  ]);
  expect(findTreeNode(configTree, "/api/v1")?.leaves.map((leaf) => leaf.name)).toEqual(["me"]);
  expect(findTreeNode(configTree, "/api/v1/server")?.leaves.map((leaf) => leaf.name)).toEqual(["config"]);
});

test("buildTree keeps a directory that is also an endpoint without duplicating it as a leaf", () => {
  const tree = buildTree([
    { method: "get", path: "/api/v1/devices" },
    { method: "get", path: "/api/v1/devices/:device_id" },
  ]);
  const v1 = findTreeNode(tree, "/api/v1");
  expect(v1?.children.map((child) => child.path)).toEqual(["/api/v1/devices"]);
  expect(v1?.leaves).toEqual([]);

  const devices = findTreeNode(tree, "/api/v1/devices");
  expect(devices?.endpoints).toHaveLength(2);
  expect(devices?.methods).toEqual(["get"]);
  expect(devices?.leaves.map((leaf) => leaf.name)).toEqual([":device_id"]);

  expect(countLeaves(tree)).toBe(1);
});

test("buildTree keeps root-level endpoint leaves", () => {
  const tree = buildTree([{ method: "get", path: "/openapi.json" }]);
  expect(tree.leaves.map((leaf) => `${leaf.name}:${leaf.methods.join(",")}`)).toEqual(["openapi.json:get"]);
  expect(tree.children).toHaveLength(0);
});

function countLeaves(node: ReturnType<typeof buildTree>): number {
  return node.leaves.length + node.children.reduce((total, child) => total + countLeaves(child), 0);
}

test("matchesEndpointQuery matches a request URL with query parameters", () => {
  const devices = {
    method: "get",
    path: "/api/v1/devices",
    summary: "Lists connected devices, optionally filtered by platform.",
    parameters: [
      {
        name: "platform",
        in: "query",
        description: "Optional platform filter.",
        schema: { type: "string", enum: ["android", "ios", "harmony", "demo"] },
      },
    ],
  };
  const deviceInfo = {
    method: "get",
    path: "/api/v1/devices/:device_id",
    summary: "Returns one device with metadata and occupancy.",
    parameters: [{ name: "device_id", in: "path", schema: { type: "string" } }],
  };
  const endpoints = [devices, deviceInfo];

  expect(
    endpoints
      .filter((endpoint) => matchesEndpointQuery(endpoint, "/api/v1/devices?platform=android"))
      .map((endpoint) => endpoint.path),
  ).toEqual(["/api/v1/devices"]);
  expect(matchesEndpointQuery(devices, "platform=android")).toBe(true);
  expect(matchesEndpointQuery(devices, "android")).toBe(true);
  expect(matchesEndpointQuery(devices, "platform=windows")).toBe(false);
  expect(matchesEndpointQuery(deviceInfo, "/api/v1/devices?platform=android")).toBe(false);
});

test("matchesEndpointQuery keeps method, summary and tag matching", () => {
  const endpoint = {
    method: "post",
    path: "/api/v1/market/plugins/:plugin_id/install",
    summary: "Installs a plugin from the configured market.",
    tags: ["market"],
  };
  expect(matchesEndpointQuery(endpoint, "POST /api/v1/market/plugins")).toBe(true);
  expect(matchesEndpointQuery(endpoint, "installs")).toBe(true);
  expect(matchesEndpointQuery(endpoint, "market")).toBe(true);
  expect(matchesEndpointQuery(endpoint, "")).toBe(true);
  expect(matchesEndpointQuery(endpoint, "?")).toBe(false);
});

test("responseContents returns every media type of a response", () => {
  const contents = responseContents({
    description: "ok",
    content: {
      "application/geo+json": { schema: { type: "object" } },
      "application/json": { schema: { type: "object" } },
      "application/xml": { schema: { type: "string" } },
    },
  });
  expect(contents.map(([contentType]) => contentType)).toEqual([
    "application/geo+json",
    "application/json",
    "application/xml",
  ]);
  expect(contents[2][1].schema).toEqual({ type: "string" });
});
