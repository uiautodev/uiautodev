/**
 * Minimal OpenAPI 3.1 types and helpers used by the in-app API browser.
 * The server generates the document at build time; the page only needs a
 * subset of the specification.
 */

export interface OpenAPIDocument {
  openapi: string;
  info: { title: string; version: string; description?: string };
  servers?: { url: string; description?: string }[];
  paths: Record<string, Record<string, OpenAPIOperation>>;
  components?: {
    schemas?: Record<string, OpenAPISchema>;
  };
  tags?: { name: string; description?: string }[];
}

export interface OpenAPIOperation {
  summary?: string;
  description?: string;
  operationId?: string;
  tags?: string[];
  deprecated?: boolean;
  parameters?: OpenAPIParameter[];
  requestBody?: OpenAPIRequestBody;
  responses?: Record<string, OpenAPIResponse>;
  "x-websocket"?: boolean;
  "x-stream"?: boolean;
}

export interface OpenAPIParameter {
  name: string;
  in: "path" | "query" | "header" | "cookie";
  required?: boolean;
  description?: string;
  schema?: OpenAPISchema;
}

export interface OpenAPIRequestBody {
  required?: boolean;
  description?: string;
  content?: Record<string, OpenAPIMediaType>;
}

export interface OpenAPIResponse {
  description?: string;
  content?: Record<string, OpenAPIMediaType>;
}

export interface OpenAPIMediaType {
  schema?: OpenAPISchema;
  description?: string;
}

export interface OpenAPISchema {
  $ref?: string;
  type?: string | string[];
  format?: string;
  title?: string;
  description?: string;
  properties?: Record<string, OpenAPISchema>;
  required?: string[];
  items?: OpenAPISchema;
  additionalProperties?: boolean | OpenAPISchema;
  oneOf?: OpenAPISchema[];
  anyOf?: OpenAPISchema[];
  allOf?: OpenAPISchema[];
  enum?: unknown[];
  example?: unknown;
  default?: unknown;
}

export interface OpenAPIEndpoint extends OpenAPIOperation {
  method: string;
  path: string;
}

export const HTTP_METHODS = ["get", "post", "put", "patch", "delete"] as const;

export function iterateEndpoints(document: OpenAPIDocument): OpenAPIEndpoint[] {
  const endpoints: OpenAPIEndpoint[] = [];
  for (const [path, item] of Object.entries(document.paths ?? {})) {
    for (const method of HTTP_METHODS) {
      const operation = item[method];
      if (operation) endpoints.push({ ...operation, method, path });
    }
  }
  return endpoints.sort(
    (a, b) => a.path.localeCompare(b.path) || a.method.localeCompare(b.method),
  );
}

export function decodeRef(ref: string): string {
  return ref.split("/").pop() ?? ref;
}

/**
 * Resolves a $ref and flattens allOf. A schema that refers back to an already
 * visited component is returned as-is so recursive types such as Node do not
 * loop forever.
 */
export function resolveSchema(
  document: OpenAPIDocument,
  schema: OpenAPISchema | undefined,
  seen = new Set<string>(),
): OpenAPISchema {
  if (!schema) return {};
  if (schema.$ref) {
    const name = decodeRef(schema.$ref);
    if (seen.has(name)) return { ...schema, description: schema.description };
    const target = document.components?.schemas?.[name];
    if (!target) return schema;
    const resolved = resolveSchema(document, target, new Set([...seen, name]));
    return {
      ...resolved,
      ...(schema.description ? { description: schema.description } : {}),
    };
  }
  if (schema.allOf?.length) {
    let merged: OpenAPISchema = { type: "object", properties: {}, required: [] };
    for (const part of schema.allOf) {
      merged = mergeSchemas(merged, resolveSchema(document, part, seen));
    }
    merged = mergeSchemas(merged, { ...schema, allOf: undefined });
    return merged;
  }
  if (schema.oneOf?.length === 1) return resolveSchema(document, schema.oneOf[0], seen);
  return schema;
}

function mergeSchemas(base: OpenAPISchema, extra: OpenAPISchema): OpenAPISchema {
  return {
    ...base,
    ...extra,
    type: extra.type ?? base.type,
    description: extra.description ?? base.description,
    properties: { ...(base.properties ?? {}), ...(extra.properties ?? {}) },
    required: [...new Set([...(base.required ?? []), ...(extra.required ?? [])])],
  };
}

export function isObjectSchema(schema: OpenAPISchema): boolean {
  return (
    schema.type === "object" ||
    Boolean(schema.properties) ||
    (typeof schema.additionalProperties === "object" && schema.additionalProperties !== null)
  );
}

export function isExpandable(schema: OpenAPISchema): boolean {
  return (
    Boolean(schema.properties) ||
    Boolean(schema.additionalProperties) ||
    Boolean(schema.items) ||
    Boolean(schema.oneOf?.length)
  );
}

export function schemaTypeLabel(document: OpenAPIDocument, schema: OpenAPISchema | undefined): string {
  if (!schema) return "any";
  if (schema.$ref) return decodeRef(schema.$ref);
  if (schema.oneOf?.length) {
    return schema.oneOf
      .map((variant) => schemaTypeLabel(document, variant))
      .filter((value, index, values) => values.indexOf(value) === index)
      .join(" | ");
  }
  if (schema.type === "array") return `${schemaTypeLabel(document, schema.items)}[]`;
  if (isObjectSchema(schema) && typeof schema.additionalProperties === "object") {
    return `map[string]${schemaTypeLabel(document, schema.additionalProperties)}`;
  }
  if (typeof schema.type === "string") {
    if (schema.format) return `${schema.type} (${schema.format})`;
    return schema.type;
  }
  if (Array.isArray(schema.type)) return schema.type.join(" | ");
  return "any";
}

/** Builds a deterministic example from a schema for the "Example" block. */
export function buildExample(
  document: OpenAPIDocument,
  schema: OpenAPISchema | undefined,
  depth = 0,
  seen = new Set<string>(),
): unknown {
  if (!schema || depth > 12) return null;
  if (schema.example !== undefined) return schema.example;
  if (schema.default !== undefined) return schema.default;
  if (schema.enum?.length) return schema.enum[0];
  if (schema.$ref) {
    const name = decodeRef(schema.$ref);
    if (seen.has(name)) return null;
    return buildExample(
      document,
      document.components?.schemas?.[name],
      depth + 1,
      new Set([...seen, name]),
    );
  }
  if (schema.oneOf?.length) return buildExample(document, schema.oneOf[0], depth + 1, seen);
  if (schema.anyOf?.length) return buildExample(document, schema.anyOf[0], depth + 1, seen);
  if (schema.allOf?.length) {
    const merged = resolveSchema(document, schema, seen);
    return buildExample(document, merged, depth + 1, seen);
  }
  if (schema.type === "array") {
    return [buildExample(document, schema.items, depth + 1, seen)];
  }
  if (isObjectSchema(schema)) {
    const result: Record<string, unknown> = {};
    for (const [name, property] of Object.entries(schema.properties ?? {})) {
      result[name] = buildExample(document, property, depth + 1, seen);
    }
    if (!schema.properties && typeof schema.additionalProperties === "object") {
      result.key = buildExample(document, schema.additionalProperties, depth + 1, seen);
    }
    return result;
  }
  switch (schema.type) {
    case "integer":
    case "number":
      return 0;
    case "boolean":
      return true;
    case "string":
      if (schema.format === "date-time") return "2025-01-01T00:00:00Z";
      if (schema.format === "byte") return "base64";
      return "string";
    default:
      return null;
  }
}

export function primaryResponse(
  responses: Record<string, OpenAPIResponse> | undefined,
): [string, OpenAPIResponse] {
  const entries = Object.entries(responses ?? {});
  const success = entries
    .filter(([code]) => code.startsWith("2"))
    .sort(([a], [b]) => Number(a) - Number(b));
  return success[0] ?? entries[0] ?? ["200", {}];
}

export function otherResponses(
  responses: Record<string, OpenAPIResponse> | undefined,
): [string, OpenAPIResponse][] {
  const [primary] = primaryResponse(responses);
  return Object.entries(responses ?? {}).filter(([code]) => code !== primary);
}

export function responseContent(
  response: OpenAPIResponse | undefined,
): [string, OpenAPIMediaType] | undefined {
  return Object.entries(response?.content ?? {})[0];
}
