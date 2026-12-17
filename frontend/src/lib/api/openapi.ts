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

export interface ApiTreeLeaf {
  name: string;
  /** HTTP methods of the endpoint(s) sharing this path segment, in display order. */
  methods: string[];
  method: string;
  path: string;
  endpoint: OpenAPIEndpoint;
}

/** One directory in the API browser; endpoints below it are grouped by path prefix. */
export interface ApiTreeNode {
  name: string;
  path: string;
  children: ApiTreeNode[];
  /** Every endpoint at or below this node, used for the directory view. */
  endpoints: OpenAPIEndpoint[];
  /** Endpoints whose final segment sits directly in this directory. */
  leaves: ApiTreeLeaf[];
  /** HTTP methods of endpoints whose path equals this node, shown on the folder row. */
  methods: string[];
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
  return endpoints.sort((a, b) => a.path.localeCompare(b.path) || a.method.localeCompare(b.method));
}

/**
 * Matches an endpoint against a docs search query. Query strings copied from a
 * request (`?platform=android`), and multiple tokens separated by whitespace or
 * `?&=`, match against the path, method, summary, tags and parameters (names,
 * descriptions and enum values).
 */
export function matchesEndpointQuery(endpoint: OpenAPIEndpoint, query: string): boolean {
  const term = query.trim().toLowerCase();
  if (!term) return true;
  const tokens = term.split(/[\s?&=]+/).filter(Boolean);
  if (tokens.length === 0) return false;
  const haystack = endpointSearchText(endpoint);
  return tokens.every((token) => haystack.includes(token));
}

function endpointSearchText(endpoint: OpenAPIEndpoint): string {
  const parts = [
    endpoint.path,
    endpoint.method,
    endpoint.summary ?? "",
    endpoint.description ?? "",
    ...(endpoint.tags ?? []),
  ];
  for (const parameter of endpoint.parameters ?? []) {
    parts.push(parameter.name, parameter.in, parameter.description ?? "");
    for (const value of parameter.schema?.enum ?? []) {
      parts.push(String(value));
    }
  }
  return parts.join("\n").toLowerCase();
}

/**
 * Builds the path-prefix tree shown in the API browser. Every endpoint becomes
 * a leaf in its parent directory, while intermediate segments become folders.
 * A path that is both a route and a prefix of longer routes is rendered as one
 * folder row carrying the methods, instead of also duplicating it as a leaf.
 */
export function buildTree(endpoints: OpenAPIEndpoint[]): ApiTreeNode {
  const directoryPaths = new Set<string>();
  for (const endpoint of endpoints) {
    const segments = endpoint.path.split("/").filter(Boolean);
    let prefix = "";
    for (const segment of segments.slice(0, -1)) {
      prefix += "/" + segment;
      directoryPaths.add(prefix);
    }
  }
  const root: ApiTreeNode = {
    name: "/",
    path: "/",
    children: [],
    endpoints: [],
    leaves: [],
    methods: [],
  };
  for (const endpoint of endpoints) {
    root.endpoints.push(endpoint);
    const segments = endpoint.path.split("/").filter(Boolean);
    let node = root;
    let prefix = "";
    for (const segment of segments.slice(0, -1)) {
      prefix += "/" + segment;
      let child = node.children.find((candidate) => candidate.path === prefix);
      if (!child) {
        child = { name: segment, path: prefix, children: [], endpoints: [], leaves: [], methods: [] };
        node.children.push(child);
      }
      child.endpoints.push(endpoint);
      node = child;
    }
    if (directoryPaths.has(endpoint.path)) continue;
    node.leaves.push({
      name: segments[segments.length - 1] ?? endpoint.path,
      methods: [endpoint.method],
      method: endpoint.method,
      path: endpoint.path,
      endpoint,
    });
  }
  // A path can be both an endpoint and the prefix of longer routes. Its folder
  // row carries the endpoint methods and its click still lists the endpoint.
  for (const endpoint of endpoints) {
    const self = findTreeNode(root, endpoint.path);
    if (self && self !== root) {
      self.endpoints.push(endpoint);
      self.methods.push(endpoint.method);
    }
  }
  sortTree(root);
  return root;
}

function methodRank(method: string): number {
  const index = HTTP_METHODS.indexOf(method.toLowerCase() as (typeof HTTP_METHODS)[number]);
  return index === -1 ? HTTP_METHODS.length : index;
}

function sortMethods(methods: string[]): string[] {
  return [...methods].sort((a, b) => methodRank(a) - methodRank(b) || a.localeCompare(b));
}

function sortTree(node: ApiTreeNode) {
  node.children.sort((a, b) => a.name.localeCompare(b.name));
  node.leaves.sort((a, b) => a.name.localeCompare(b.name) || a.method.localeCompare(b.method));
  groupLeafMethods(node);
  for (const child of node.children) sortTree(child);
}

/**
 * Merges the leaves of one directory that share a path into a single row so
 * "GET apps / POST apps" renders as "apps" with GET and POST badges instead of
 * two rows that only differ by method. The merged row keeps the first endpoint
 * (GET preferred); selecting it shows that endpoint.
 */
function groupLeafMethods(node: ApiTreeNode) {
  node.methods = sortMethods(node.methods);
  if (node.leaves.length < 2) {
    for (const leaf of node.leaves) leaf.methods = sortMethods(leaf.methods);
    return;
  }
  const leavesByPath = new Map<string, ApiTreeLeaf[]>();
  for (const leaf of node.leaves) {
    const group = leavesByPath.get(leaf.path);
    if (group) group.push(leaf);
    else leavesByPath.set(leaf.path, [leaf]);
  }
  node.leaves = [...leavesByPath.values()].map((group) => {
    if (group.length === 1) {
      const leaf = group[0];
      return { ...leaf, methods: sortMethods(leaf.methods) };
    }
    const ordered = [...group].sort(
      (a, b) => methodRank(a.method) - methodRank(b.method) || a.method.localeCompare(b.method),
    );
    const first = ordered[0];
    return {
      ...first,
      methods: sortMethods(group.flatMap((leaf) => leaf.methods)),
    };
  });
}

export function findTreeNode(node: ApiTreeNode, path: string): ApiTreeNode | undefined {
  if (node.path === path) return node;
  for (const child of node.children) {
    const found = findTreeNode(child, path);
    if (found) return found;
  }
  return undefined;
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
    return buildExample(document, document.components?.schemas?.[name], depth + 1, new Set([...seen, name]));
  }
  if (schema.oneOf?.length) return buildExample(document, schema.oneOf[0], depth + 1, seen);
  if (schema.anyOf?.length) return buildExample(document, schema.anyOf[0], depth + 1, seen);
  if (schema.allOf?.length) {
    const merged = resolveSchema(document, schema, seen);
    return buildExample(document, merged, depth + 1, seen);
  }
  if (schema.type === "array") {
    // A recursive element would otherwise render as [null]; an empty array
    // keeps the tree shape without implying a child value.
    if (schema.items?.$ref && seen.has(decodeRef(schema.items.$ref))) return [];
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

export function primaryResponse(responses: Record<string, OpenAPIResponse> | undefined): [string, OpenAPIResponse] {
  const entries = Object.entries(responses ?? {});
  const success = entries.filter(([code]) => code.startsWith("2")).sort(([a], [b]) => Number(a) - Number(b));
  return success[0] ?? entries[0] ?? ["200", {}];
}

export function otherResponses(responses: Record<string, OpenAPIResponse> | undefined): [string, OpenAPIResponse][] {
  const [primary] = primaryResponse(responses);
  return Object.entries(responses ?? {}).filter(([code]) => code !== primary);
}

export function responseContents(response: OpenAPIResponse | undefined): [string, OpenAPIMediaType][] {
  return Object.entries(response?.content ?? {});
}
