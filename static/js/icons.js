const SETI_THEME_URL = "/static/vendor/seti/vs-seti-icon-theme.json";
const DEFAULT_ICON = { fontCharacter: "\\E023", fontColor: "#d4d7d6" };
const folderPaths = {
  closed: "M2 4.5V6h3.586a.5.5 0 0 0 .353-.146L7.293 4.5 5.939 3.146A.5.5 0 0 0 5.586 3H3.5A1.5 1.5 0 0 0 2 4.5Zm-1 0A2.5 2.5 0 0 1 3.5 2h2.086c.398 0 .779.158 1.06.439L8.208 4H12.5A2.5 2.5 0 0 1 15 6.5v5a2.5 2.5 0 0 1-2.5 2.5h-9A2.5 2.5 0 0 1 1 11.5v-7ZM2 7v4.5A1.5 1.5 0 0 0 3.5 13h9a1.5 1.5 0 0 0 1.5-1.5v-5A1.5 1.5 0 0 0 12.5 5H8.207L6.646 6.561A1.5 1.5 0 0 1 5.586 7H2Z",
  open: "M2 4.5v4.6l.924-1.6A3 3 0 0 1 5.522 6h6.393A1.5 1.5 0 0 0 10.5 5H7a.5.5 0 0 1-.354-.146L4.94 3.146A.5.5 0 0 0 4.586 3H3.5A1.5 1.5 0 0 0 2 4.5Zm5.069 9.495A.5.5 0 0 1 7 14H3.5A2.5 2.5 0 0 1 1 11.5v-7A2.5 2.5 0 0 1 3.5 2h1.086c.398 0 .779.158 1.06.439L7.208 4H10.5a2.5 2.5 0 0 1 2.458 2.041A2.5 2.5 0 0 1 14.662 9.75l-1.585 2.745a3 3 0 0 1-2.598 1.5h-3.41ZM5.522 7a2 2 0 0 0-1.732 1l-1.585 2.745a1.5 1.5 0 0 0 1.299 2.25h6.975a2 2 0 0 0 1.732-1L13.796 9.25A1.5 1.5 0 0 0 12.497 7H5.522Z"
};

const extensionLanguageIds = {
  asm: "x86asm", bash: "shellscript", bat: "bat", c: "c", cc: "cpp", cpp: "cpp", cs: "csharp",
  cxx: "cpp", dart: "dart", ex: "elixir", exs: "elixir", fs: "fsharp", fsx: "fsharp", go: "go",
  gql: "graphql", graphql: "graphql", h: "c", hh: "cpp", hpp: "cpp", hs: "haskell", hxx: "cpp",
  java: "java", js: "javascript", json: "json", jsonc: "jsonc", jsx: "javascriptreact", kt: "kotlin",
  kts: "kotlin", less: "less", lua: "lua", md: "markdown", mdx: "markdown", mjs: "javascript",
  php: "php", pl: "perl", pm: "perl", ps1: "powershell", py: "python", pyi: "python", pyw: "python",
  r: "r", rb: "ruby", rmd: "r", rs: "rust", sass: "sass", scala: "scala", scss: "scss", sh: "shellscript",
  sql: "sql", svelte: "svelte", swift: "swift", ts: "typescript", tsx: "typescriptreact", vue: "vue",
  xml: "xml", yaml: "yaml", yml: "yaml", zsh: "shellscript"
};

const setiTheme = await loadSetiTheme();

async function loadSetiTheme() {
  try {
    const response = await fetch(SETI_THEME_URL);
    if (!response.ok) throw new Error(`Seti theme request failed: ${response.status}`);
    return await response.json();
  } catch (_) {
    return { file: "_default", fileExtensions: {}, fileNames: {}, languageIds: {}, iconDefinitions: { _default: DEFAULT_ICON } };
  }
}

function fileIconDefinition(entry) {
  const name = String(entry.name || "").toLowerCase();
  let iconId = setiTheme.fileNames[name];
  const parts = name.split(".");

  if (!iconId) {
    for (let index = 1; index < parts.length; index += 1) {
      iconId = setiTheme.fileExtensions[parts.slice(index).join(".")];
      if (iconId) break;
    }
  }

  if (!iconId) {
    const extension = parts.length > 1 ? parts[parts.length - 1] : "";
    let language = String(entry.language || "").toLowerCase();
    if (!language && (name === ".gitignore" || name === ".dockerignore")) language = "ignore";
    iconId = setiTheme.languageIds[language];
    if (!iconId) iconId = setiTheme.languageIds[extensionLanguageIds[extension] || extension];
  }

  return setiTheme.iconDefinitions[iconId || setiTheme.file] || DEFAULT_ICON;
}

function fontCharacter(value) {
  const code = Number.parseInt(String(value || "").replace(/^\\/, ""), 16);
  return Number.isFinite(code) ? String.fromCodePoint(code) : "";
}

export function createFileIcon(entry, expanded, className) {
  const icon = document.createElement("span");
  const folder = entry.type === "directory";
  icon.className = `file-icon ${folder ? "folder-file-icon" : "seti-file-icon"}${className ? ` ${className}` : ""}`;
  icon.setAttribute("aria-hidden", "true");
  if (folder) {
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    const path = document.createElementNS("http://www.w3.org/2000/svg", "path");
    svg.setAttribute("viewBox", "0 0 16 16");
    path.setAttribute("d", folderPaths[expanded ? "open" : "closed"]);
    svg.appendChild(path);
    icon.appendChild(svg);
  } else {
    const definition = fileIconDefinition(entry);
    icon.textContent = fontCharacter(definition.fontCharacter);
    icon.style.color = definition.fontColor || DEFAULT_ICON.fontColor;
  }
  return icon;
}
