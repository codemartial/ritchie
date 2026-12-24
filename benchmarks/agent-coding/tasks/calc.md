Write an integer expression evaluator. Expressions contain non-negative integer literals, `+`, `-`, `*`, `/` (integer division), and parentheses, with no spaces, and the usual precedence and left associativity.

- Define a failure type `BadExpr` carrying `at`, the zero-based byte position where parsing failed, signalled the way the language does for typed, recoverable failures and recovered in the caller.
- Implement a recursive-descent parser: a record holding the text and the current position, with functions or methods for expressions, terms, and factors that advance the position. Parse digit runs with the language's standard integer parsing function.
- A missing number fails at the position where the number should start; a missing `)` fails at the current position; text left over after a complete expression fails at the position of the first unconsumed character.
- In `solve`, evaluate `1+2*3`, `(1+2)*3`, `20/(3+1)-2`, `2*(3+4)*5`, `7-`, and `4)` in that order, outputting `INPUT -> VALUE` or, on failure, `INPUT -> error at POS`.
