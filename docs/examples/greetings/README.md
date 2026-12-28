# Greetings

This is the program on the home page of <https://ritchie.dev/>. It greets
new and registered users, prints a line in place of a mail to each new
user, and counts the users of each name. It declares one entity, one
service, one stream, and one view in a single file,
[`greetings.ri`](greetings.ri).

Run it on an empty store in memory with:

```sh
ritchie run --data= greetings.ri
```

```text
Hello new user Ada
Sending mail to Ada <ada@example.com>
Hello registered user Ada
Hello new user Ada
Hello new user Zoe
Sending mail to Ada <a.l@example.com>
Sending mail to Zoe <zoe@example.com>
[%View { name: "Ada", total: 2 }, %View { name: "Zoe", total: 1 }]
```

The other lines keep this order, but each `Sending mail` line can come
later, because `@Service.consume` runs asynchronously after its event is
committed.

- `$User` is an entity, and `unique Email email` means that no two users
  have the same email.
- `$User.register` creates the user and publishes `Joined` in one
  transaction, so the user and the event are stored together.
- `@Service.consume(Joined e) <~ Events` is a consumer: the runtime calls
  it for each `Joined` event.
- In `@Service.hello`, `create` raises `Duplicate!` when the email is
  taken. The `handle` arm then finds the user with
  `$User[email: email]` and returns the greeting for a registered user.
- `%View.userStats` is a query. It groups the stored users by name and
  returns one `%View` row for each name.

Without `--data=`, the users are kept in `greetings.db` in the current
directory. A second run then greets every user as registered and prints no
`Sending mail` line.
