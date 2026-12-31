// See internal/view/compile.go for the template syntax.
module.exports = grammar({
  name: "grail",
  word: $ => $.identifier,

  rules: {
    template: $ => repeat($._item),
    _item: $ => choice(
      $.text, $.output, $.if_block, $.for_block, $.render,
      $.render_block, $.helper_block, $.yield,
    ),

    // A lone brace is ordinary text, including in inline CSS and JavaScript.
    text: _ => choice(/[^{]+/, "{"),
    output: $ => seq("{{", $._value, "}}"),

    if_block: $ => seq(
      "{%", "if", $._condition, "%}", repeat($._item),
      $._if_tail,
    ),
    _if_tail: $ => choice(
      $.end,
      seq($.else_tag, repeat($._item), $.end),
      seq($.else_if_tag, repeat($._item), $._if_tail),
    ),
    else_if_tag: $ => seq("{%", "else", "if", $._condition, "%}"),
    else_tag: _ => seq("{%", "else", "%}"),
    for_block: $ => seq(
      "{%", "for", optional(seq(field("index", $.identifier), ",")), field("binding", $.identifier), "in", $._value, "%}",
      repeat($._item), optional(seq($.else_tag, repeat($._item))), $.end,
    ),
    end: _ => seq("{%", "end", "%}"),

    _partial: $ => seq("{%", "render", field("path", $.string), optional(seq(",", $._value))),
    render: $ => seq($._partial, "%}"),
    render_block: $ => seq($._partial, "do", "%}", repeat($._item), $.end),
    yield: _ => seq("{%", "yield", "%}"),
    helper_block: $ => seq(
      "{%", $.call, "do", optional($.parameters), "%}", repeat($._item), $.end,
    ),
    parameters: $ => seq("|", $.identifier, repeat(seq(",", $.identifier)), "|"),

    _condition: $ => choice(
      $._value, $.number, $.nil, $.negation, $.binary_expression,
      $.parenthesized_expression,
    ),
    parenthesized_expression: $ => seq("(", $._condition, ")"),
    negation: $ => prec(4, seq("!", $._condition)),
    binary_expression: $ => choice(
      prec.left(1, seq($._condition, "||", $._condition)),
      prec.left(2, seq($._condition, "&&", $._condition)),
      prec.left(3, seq($._condition, choice("==", "!=", ">", "<", ">=", "<="), $._condition)),
    ),

    _value: $ => choice($.identifier, $.string, $.selector, $.call),
    selector: $ => seq($._value, ".", field("member", $.identifier)),
    call: $ => seq(field("function", choice($.identifier, $.selector)), $.arguments),
    arguments: $ => seq("(", optional(seq($._argument, repeat(seq(",", $._argument)), optional(","))), ")"),
    _argument: $ => choice($._literal, $.option),
    // LinkTo("Edit", path, class: ["btn"], data: {turbo_frame: "_top"})
    option: $ => seq(field("name", choice($.identifier, $.string)), ":", field("value", $._literal)),
    _literal: $ => choice($._value, $.signed_number, $.group, $.list),
    signed_number: _ => /-?(0|[1-9][0-9]*)(\.[0-9]+)?/,
    group: $ => seq("{", optional(seq($.option, repeat(seq(",", $.option)), optional(","))), "}"),
    list: $ => seq("[", optional(seq($._literal, repeat(seq(",", $._literal)), optional(","))), "]"),
    identifier: _ => /[\p{L}_][\p{L}\p{Nd}_]*/,
    string: _ => choice(/"([^"\\\n]|\\.)*"/, /`[^`]*`/),
    number: _ => choice("0", /[1-9][0-9]*/),
    nil: _ => "nil",
  },
});
