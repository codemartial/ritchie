# Rules for every task

Each task statement describes a computation and the lines it outputs. These
rules say how a program delivers those lines, and they apply to every task.

- The program computes the task in a function `solve` that takes no
  arguments and returns the output text. The output text is the task's output
  lines in order, joined with a single line feed (`"\n"`) between consecutive
  lines, with no line feed after the last line. Where a task statement says
  "output", it means adding a line to this text, and where it says "in
  `solve`", the work happens in `solve` or in functions that `solve` calls.
- Every call to `solve` performs the whole computation from the task's
  inputs, which are written in the program, and keeps no state from one call
  to the next.
- The main function calls `solve` 100,000 times. It keeps an integer total
  that starts at 0, and after each call it adds the length in bytes of the
  returned text to the total. All output text is ASCII, so its length in
  bytes equals its length in characters.
- After the last call, the main function writes the text that the last call
  returned as its lines, followed by one more line `checksum N`, where N is
  the total. For a task whose output text is 77 bytes long, the program
  writes the task's lines and then `checksum 7700000`.

The orders task adds a server, which its statement describes.
