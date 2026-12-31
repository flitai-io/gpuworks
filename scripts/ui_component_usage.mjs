#!/usr/bin/env node
// node scripts/ui_component_usage.mjs [--json] [--component Name] [--changed file ...]
import { createRequire } from "node:module";
import { dirname, join, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const ui = join(root, "ui");
const ts = createRequire(join(ui, "package.json"))("typescript");
const rel = path => relative(root, path).split(sep).join("/");
const shared = /^ui\/src\/(components\/ui|ui-kit)\//;
const pickers = new Set(["ui/src/nodes/NodePicker.tsx", "ui/src/pages/InstanceRecordPicker.tsx"]);
const optionFields = new Map([
  ["OptionSelect", "label"], ["SuggestInput", "label"], ["MultiSelect", "detail"],
  ["InstanceRecordPicker", "content"],
]);
const variants = type => type.isUnion() ? type.types : [type];
const merge = shapes => shapes.includes("rich") ? "rich" : shapes.includes("unknown") ? "unknown" : "text";

function typeShape(type) {
  // A ReactNode slot can still hold plain text. Its declaration alone proves neither shape.
  if (type.aliasSymbol?.name === "ReactNode") return "unknown";
  const shapes = variants(type).map(part => {
    if (part.flags & (ts.TypeFlags.StringLike | ts.TypeFlags.NumberLike | ts.TypeFlags.BooleanLike |
        ts.TypeFlags.BigIntLike | ts.TypeFlags.Null | ts.TypeFlags.Undefined | ts.TypeFlags.Never)) return "text";
    if (["Element", "ReactElement", "ReactPortal"].includes(part.symbol?.name)) return "rich";
    return "unknown";
  });
  return shapes.includes("unknown") ? "unknown" : merge(shapes);
}

function contentReader(checker) {
  const symbolAt = node => {
    const symbol = checker.getSymbolAtLocation(node);
    return symbol?.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
  };

  const childrenOf = node => node.children.filter(child =>
    !(ts.isJsxText(child) && !child.text.trim()) && !(ts.isJsxExpression(child) && !child.expression));
  const translation = node => ts.isCallExpression(node) && /^(?:i18n\.t|t(?:[A-Z]\w*)?)$/.test(node.expression.getText());

  function shape(node, seen = new Set()) {
    if (!node || seen.has(node)) return "unknown";
    seen.add(node);
    if (ts.isJsxText(node) || ts.isStringLiteralLike(node) || ts.isTemplateExpression(node)) return "text";
    if (ts.isJsxElement(node)) {
      const children = childrenOf(node);
      if (children.length === 1 && /^[a-z]/.test(node.openingElement.tagName.getText())) {
        const child = children[0];
        if (ts.isJsxText(child)) return "text";
        if (ts.isJsxExpression(child) && child.expression &&
          (translation(child.expression) || typeShape(checker.getTypeAtLocation(child.expression)) === "text")) return "text";
      }
      return "rich";
    }
    if (ts.isJsxSelfClosingElement(node) || ts.isJsxFragment(node)) return "rich";
    if (ts.isJsxExpression(node)) return shape(node.expression, seen);
    if (ts.isParenthesizedExpression(node) || ts.isAsExpression(node) || ts.isSatisfiesExpression(node)) return shape(node.expression, seen);
    if (ts.isConditionalExpression(node)) return merge([shape(node.whenTrue, seen), shape(node.whenFalse, seen)]);
    if (translation(node)) return "text";
    const type = checker.getTypeAtLocation(node);
    const known = typeShape(type);
    if (known === "text") return known;
    const decl = ts.isCallExpression(node) ? checker.getResolvedSignature(node)?.declaration
      : ts.isFunctionLike(node) ? node : symbolAt(node)?.valueDeclaration;
    if (decl?.initializer && (ts.isVariableDeclaration(decl) || ts.isPropertyAssignment(decl))) return shape(decl.initializer, seen);
    if (decl?.body && ts.isFunctionLike(decl)) {
      if (!ts.isBlock(decl.body)) return shape(decl.body, seen);
      const returns = [];
      ts.forEachReturnStatement(decl.body, statement => { returns.push(shape(statement.expression, seen)); });
      if (returns.length) return merge(returns);
    }
    return known;
  }

  function optionShape(type, field, location, grouped = false) {
    return merge(variants(type).map(array => {
      if (array.flags & (ts.TypeFlags.Undefined | ts.TypeFlags.Null)) return "text";
      const items = array.getNumberIndexType();
      if (!items) return "unknown";
      return merge(variants(items).map(item => {
        if (item.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown | ts.TypeFlags.TypeParameter)) return "unknown";
        const group = item.getProperty("options");
        if (group && !grouped) return optionShape(checker.getTypeOfSymbolAtLocation(group, location), field, location, true);
        const prop = item.getProperty(field);
        if (!prop) return "text";
        const init = prop.valueDeclaration?.initializer;
        return init ? shape(init) : typeShape(checker.getTypeOfSymbolAtLocation(prop, location));
      }));
    }));
  }

  function forwards(node) {
    if (!node) return false;
    if (ts.isJsxExpression(node)) return forwards(node.expression);
    if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken) {
      return forwards(node.left) && typeShape(checker.getTypeAtLocation(node.right)) === "text";
    }
    const name = ts.isPropertyAccessExpression(node) ? node.name : node;
    return ts.isIdentifier(name) && ["label", "children"].includes(name.text) &&
      fromParameter(ts.isPropertyAccessExpression(node) ? node.expression : node);
  }

  function fromParameter(node) {
    const decl = ts.isIdentifier(node) && symbolAt(node)?.valueDeclaration;
    if (!decl) return false;
    return ts.isParameter(decl) || (ts.isBindingElement(decl) && ts.isParameter(decl.parent.parent));
  }

  function forwardedList(node) {
    if (!node) return false;
    return fromParameter(ts.isPropertyAccessExpression(node) ? node.expression : node);
  }

  function read(tag) {
    const symbol = symbolAt(tag.tagName);
    const declaration = symbol?.valueDeclaration;
    if (!declaration) return;
    const source = rel(declaration.getSourceFile().fileName);
    if (!shared.test(source) && !pickers.has(source)) return;
    const component = declaration.name?.text ?? symbol.name;
    const values = new Map();
    for (const attr of tag.attributes.properties) {
      if (ts.isJsxSpreadAttribute(attr)) {
        const spread = checker.getTypeAtLocation(attr.expression);
        // Only initializers describe values actually supplied by a spread.
        // A props interface can have hundreds of absent optional attributes.
        const before = values.size;
        for (const prop of spread.getProperties()) {
          const decl = prop.valueDeclaration;
          if (decl && ts.isPropertyAssignment(decl)) values.set(prop.name, decl.initializer);
          if (decl && ts.isShorthandPropertyAssignment(decl)) values.set(prop.name, decl.name);
        }
        if (before === values.size) values.set("...", attr.expression);
      } else {
        const init = attr.initializer;
        values.set(attr.name.getText(), init && ts.isJsxExpression(init) ? init.expression : init);
      }
    }
    const props = [...values.keys()];
    const attribute = name => values.get(name);
    const children = ts.isJsxOpeningElement(tag) && ts.isJsxElement(tag.parent) ? childrenOf(tag.parent) : [];
    const field = optionFields.get(component);
    const option = field != null || ["SelectItem", "ComboboxItem"].includes(component);
    const list = attribute(component === "InstanceRecordPicker" ? "choices" : "options");
    const slot = attribute("children");
    const spread = attribute("...");
    const spreadSlot = spread && checker.getTypeAtLocation(spread).getProperty("children");
    function content() {
      if (field) {
        if (list) return optionShape(checker.getTypeAtLocation(list), field, list);
        return component === "MultiSelect" && !props.includes("...") ? "text" : "unknown";
      }
      if (children.length > 1 && children.some(child => ts.isJsxElement(child) ||
        (ts.isJsxExpression(child) && typeShape(checker.getTypeAtLocation(child.expression)) === "rich"))) return "rich";
      if (children.length) return merge(children.map(child => shape(child)));
      return shape(attribute("children") ?? attribute("label") ?? attribute("content") ?? attribute("title"));
    }
    const file = tag.getSourceFile();
    const path = rel(file.fileName);
    const value = content();
    // A local JSX variable can also be named label or children.
    const forwarded = value === "unknown" && option && (field ? forwardedList(list)
      : children.length ? children.length === 1 && forwards(children[0]) : slot ? forwards(slot) : !!spreadSlot);
    return { component, source, file: path, line: file.getLineAndCharacterOfPosition(tag.getStart()).line + 1,
      props, content: value, option, forwarded };
  }
  return read;
}

// Use the compiler's own module graph: page attribution cannot distinguish
// re-exports, renamed imports or local variables shadowing a component.
export function componentUsage(extraSources = {}) {
  const config = ts.readConfigFile(join(ui, "tsconfig.json"), ts.sys.readFile);
  const { fileNames, options } = ts.parseJsonConfigFileContent(config.config, ts.sys, ui);
  const host = ts.createCompilerHost(options);
  const readFile = host.readFile;
  host.readFile = path => extraSources[rel(path)] ?? readFile(path);
  const program = ts.createProgram([...fileNames, ...Object.keys(extraSources).map(path => join(root, path))], options, host);
  const read = contentReader(program.getTypeChecker());
  const sites = [];
  function visit(node) {
    if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) {
      const site = read(node);
      if (site) sites.push(site);
    }
    ts.forEachChild(node, visit);
  }
  for (const file of program.getSourceFiles()) {
    if (rel(file.fileName).startsWith("ui/src/") && /\.[jt]sx$/.test(file.fileName)) visit(file);
  }
  return sites.sort((a, b) => a.component.localeCompare(b.component) || a.file.localeCompare(b.file) || a.line - b.line);
}

export function changedUsage(sites, files) {
  const changed = new Set(files);
  const affected = new Set(files);
  // A change to a primitive reaches pages through shared compositions too.
  for (const source of affected) {
    for (const site of sites) {
      if (site.source === source && (shared.test(site.file) || pickers.has(site.file))) affected.add(site.file);
    }
  }
  return sites.filter(site => changed.has(site.file) || affected.has(site.source));
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const args = process.argv.slice(2);
  const changed = [], json = args.includes("--json");
  let component;
  for (let i = 0; i < args.length; i++) {
    if (args[i] === "--json") continue;
    if (args[i] === "--component") {
      component = args[++i];
      if (!component || component.startsWith("--")) throw new Error("--component needs a name");
    }
    else if (args[i] === "--changed") {
      while (args[i + 1] && !args[i + 1].startsWith("--")) {
        const path = args[++i];
        changed.push(path.startsWith("ui/") ? path : rel(resolve(path)));
      }
    } else throw new Error(`Unknown argument: ${args[i]}`);
  }
  let sites = componentUsage();
  if (changed.length) sites = changedUsage(sites, changed);
  if (component) sites = sites.filter(site => site.component === component);
  if (json) console.log(JSON.stringify(sites, null, 2));
  else for (const site of sites) console.log(`${site.component}  ${site.file}:${site.line}  ${site.content}  ${site.props.join(" ")}`);
}
