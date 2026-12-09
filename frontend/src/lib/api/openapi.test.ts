// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import {
  buildExample,
  decodeRef,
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
  expect(example).toEqual({ children: [null] });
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
