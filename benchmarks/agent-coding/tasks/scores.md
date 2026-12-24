Write a score summary. Use this multi-line text as the input, written in the program as one string literal with embedded newlines (one record per line):

```
ada: 90
bo : 75
ada:80
cy: x
bo: 85
dee:100
```

Each line is `name:score`, with optional spaces around both parts. Split the input into lines and each line on `:`, trim both parts, and parse the score with the language's standard integer parsing function. Count and skip lines whose score fails to parse. Collect each name's scores in a map from name to a list of integers. Then, for each name in ascending order, output `NAME: n=COUNT avg=AVG best=BEST`, where AVG is the integer average (total divided by count, truncated), and finally output `malformed M`.
