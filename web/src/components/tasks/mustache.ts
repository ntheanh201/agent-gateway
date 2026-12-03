/**
 * Minimal Mustache scanner used to discover the parameters a prompt template
 * expects. Mirrors the compiled console's behaviour closely enough for the
 * parameter dialog: plain variables, dotted names, sections (including
 * inverted sections) and `{{.}}` inside sections.
 */
export type MustacheField =
  | { kind: "string"; name: string }
  | { kind: "boolean"; name: string }
  | { kind: "object"; name: string; fields: MustacheField[] }
  | { kind: "array"; name: string; primitive: boolean; fields: MustacheField[] };

interface InternalNode {
  name: string;
  children: InternalNode[];
  isSection: boolean;
  primitive: boolean;
}

const TOKEN_PATTERN = /\{\{\{?\s*([^{}]*?)\s*\}?\}\}/g;

function createNode(name: string, isSection = false): InternalNode {
  return { name, children: [], isSection, primitive: false };
}

function findOrCreate(children: InternalNode[], name: string, isSection: boolean): InternalNode {
  const existing = children.find((child) => child.name === name);
  if (existing) {
    if (isSection) existing.isSection = true;
    return existing;
  }
  const node = createNode(name, isSection);
  children.push(node);
  return node;
}

function toFields(children: InternalNode[]): MustacheField[] {
  const fields: MustacheField[] = [];
  const seen = new Set<string>();
  for (const child of children) {
    if (seen.has(child.name)) continue;
    seen.add(child.name);
    if (!child.isSection) {
      fields.push({ kind: "string", name: child.name });
      continue;
    }
    if (child.primitive) {
      fields.push({ kind: "array", name: child.name, primitive: true, fields: [] });
      continue;
    }
    if (child.children.length === 0) {
      fields.push({ kind: "boolean", name: child.name });
      continue;
    }
    fields.push({
      kind: "array",
      name: child.name,
      primitive: false,
      fields: toFields(child.children),
    });
  }
  return fields;
}

/** Return the top-level fields referenced by a Mustache template. */
export function parsePromptParams(template: string): MustacheField[] {
  if (!template) return [];
  const root = createNode("__root__");
  const stack: InternalNode[] = [root];

  let match: RegExpExecArray | null;
  TOKEN_PATTERN.lastIndex = 0;
  while ((match = TOKEN_PATTERN.exec(template)) !== null) {
    let token = match[1].trim();
    if (!token) continue;
    const sigil = token[0];
    const top = stack[stack.length - 1];

    if (sigil === "!" || sigil === ">") continue;

    if (sigil === "#" || sigil === "^") {
      const name = token.slice(1).trim();
      if (!name) continue;
      const node = findOrCreate(top.children, name, true);
      stack.push(node);
      continue;
    }

    if (sigil === "/") {
      if (stack.length > 1) stack.pop();
      continue;
    }

    if (sigil === "&") token = token.slice(1).trim();

    if (token === ".") {
      top.primitive = true;
      continue;
    }

    findOrCreate(top.children, token, false);
  }

  return toFields(root.children);
}

/** Flatten a field tree into the display names shown in "Detected parameters". */
export function collectParamNames(fields: MustacheField[], prefix = ""): string[] {
  const names: string[] = [];
  for (const field of fields) {
    const path = prefix ? `${prefix}.${field.name}` : field.name;
    if (field.kind === "object") {
      names.push(...collectParamNames(field.fields, path));
    } else if (field.kind === "array" && !field.primitive && field.fields.length > 0) {
      names.push(path);
      names.push(...collectParamNames(field.fields, `${path}[]`));
    } else {
      names.push(path);
    }
  }
  return names;
}

export function hasPromptParams(template: string): boolean {
  return parsePromptParams(template).length > 0;
}
