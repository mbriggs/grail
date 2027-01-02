import highlight from "./highlight.min.js"

// Keep the bundled grammars for comments, strings and language keywords.
// Add the distinctions that matter when following calls through an example.
const call = {scope: "title.function", match: /\b(?!func\b)\w+(?=(?:\[[\w.* ,]+\])?\()/}
const field = {scope: "property", match: /(?<=\.)[A-Za-z_]\w*/}
const operator = {scope: "operator", match: /:=|==|!=|<=|>=|<-|&&|\|\||%(?!\})|[-+*&!:=<>]/}
const go = highlight.getLanguage("go")
highlight.registerLanguage("go", h => h.inherit(go, {
  // Treat functions and methods alike, including declarations with receivers.
  contains: [
    call,
    {scope: "type", match: /\b[A-Z]\w*(?=[\[{])/},
    field,
    {scope: "type", match: /\b[A-Z]\w*/},
    operator,
    ...go.contains.filter(mode => mode.className !== "function"),
  ],
}))

highlight.registerLanguage("grail", h => ({
  name: "Grail",
  // Suspend HTML even inside an attribute. A string in a Grail expression
  // can use the same quotes as the attribute that surrounds it.
  subLanguage: "xml",
  contains: [{
    variants: [
      {begin: /\{\{/, end: /\}\}/},
      {begin: /\{%/, end: /%\}/},
    ],
    beginScope: "meta", endScope: "meta",
    keywords: {
      keyword: "if else for in end render do yield helper",
      variable: "data view",
      literal: "true false nil",
    },
    contains: [h.QUOTE_STRING_MODE, h.NUMBER_MODE, call, field, operator],
  }],
}))

// In queries.sql the leading comments declare a Go function. Keep its
// signature distinct from both SQL comments and the inputs in the query.
const sql = highlight.getLanguage("sql")
highlight.registerLanguage("sql", h => h.inherit(sql, {
  contains: [
    {
      match: [/^-- name:/, /[ \t]+/, /\w+/, /[ \t]+/, /:\w+/],
      scope: {1:"meta", 3:"title.function", 5:"keyword"},
    },
    {begin: /^-- (?:params|result):/, beginScope: "meta", end: /$/, subLanguage: "go"},
    {scope: "variable", match: /(?<![:@\w])(?:[:@][A-Za-z_]\w*|\$[1-9]\d*)/},
    {scope: "keyword", match: /\b(?:LIMIT|OFFSET)\b/},
    ...sql.contains,
  ],
}))

const bash = highlight.getLanguage("bash")
highlight.registerLanguage("bash", h => h.inherit(bash, {
  contains: [
    {scope: "built_in", match: /(?<![\w/.-])(?:(?:bin\/)?grail|go|git|pg_dump|pg_restore)(?=\s|$)/},
    {scope: "variable", match: /\b[A-Z][A-Z0-9_]*(?==)/},
    {scope: "attr", match: /(?<=\s)--?[\w-]+/},
    {scope: "type", match: /:\w+\b/},
    ...bash.contains,
  ],
}))

// The bundle has no grammar for the server's configuration files.
highlight.registerLanguage("ini", () => ({
  contains: [
    {scope: "keyword", match: /^\[\w+\]/m},
    {scope: "variable", match: /^\w+(?==)/m},
  ],
}))
highlight.registerLanguage("caddyfile", () => ({
  contains: [{scope: "keyword", match: /^\s+\w+/m}],
}))

export default highlight
