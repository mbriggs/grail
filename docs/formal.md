# Checking subscription lifetimes

## Rails calibration

[rails-formal at 6020ad7](https://github.com/rafaelfranca/rails-formal/tree/6020ad7f882d822a78a9116cdc14613440e2e0c6/action_cable/pubsub)
models two callers that can confirm a subscription. The worker finishes
subscribing and the adapter reports success. In TLC's 20-state trace both
decrement the counter, read zero and check the unsent flag before either
transmits. Both send. [Rails #59751](https://github.com/rails/rails/pull/59751)
makes the right to send an atomic claim. The sent flag still records
completion. One subscriber suffices, with no broker failure.

Use [TLA+ tools v1.8.0](https://github.com/tlaplus/tlaplus/releases/tag/v1.8.0)
(`tla2tools.jar` SHA-256 `23fd7a13617b05a86f2ed3de0d86776968fa1f4096bbff2f5db98190728d091d`,
TLC revision 5e4bb0c). From Grail with sibling checkouts, set `jar` to the
absolute jar path and run in a fresh results directory.

```sh
ref=$PWD/../rails-formal/action_cable/pubsub
results=$(mktemp -d)
cp "$ref/PubSub.tla" "$ref/before_59751.cfg" "$ref/confirmed_once.cfg" "$results/"
(
  cd "$results" || exit 1
  sed 's/ClaimsConfirmation = FALSE/ClaimsConfirmation = TRUE/' before_59751.cfg > repaired.cfg
  for name in before_59751 repaired confirmed_once; do
    java -XX:+UseParallelGC -Xmx1g -cp "$jar" tlc2.TLC -workers 1 -seed 1 \
      -config "$name.cfg" PubSub.tla > "$name.log" 2>&1 && code=0 || code=$?
    echo "$name $code"
  done
)
```

| ConfirmedOnce configuration | Generated | Distinct | Result | TLC elapsed |
| --- | ---: | ---: | --- | ---: |
| before_59751 | 89 | 59 | Violation, exit 12 | <1 s |
| Only ClaimsConfirmation changed | 86 | 55 | Exhausted, exit 0 | <1 s |
| confirmed_once | 1,166,190 | 328,222 | Exhausted, exit 0 | 7 s |

These are single-worker observations on Java 25.0.2, macOS arm64.
The wider Redis configuration allows two subscribers, rejection, departure
and one drop. All three disable deadlock checking, messages and shutdown.
They check at most one confirmation, without promising a successful one.

### Ruby replay

With Rails 72fd525d9c012ecfe8177eeeb7988000a7cd873b, Ruby 4.0.10 and
the Action Cable test dependencies including minitest-mock 5.27.0,
run the reference test twice. For the second run change only
[Channel::Base](https://github.com/rails/rails/blob/5a046ace6cf/actioncable/lib/action_cable/channel/base.rb)
in a private copy of the library so the autoloader sees the replacement.

```sh
ac=../rails/actioncable
cp -R "$ac/lib" "$results/lib"
curl -fsSL https://raw.githubusercontent.com/rails/rails/5a046ace6cf/actioncable/lib/action_cable/channel/base.rb \
  -o "$results/lib/action_cable/channel/base.rb"
for lib in "$ac/lib" "$results/lib"; do
  ruby -I"$ac/test" -I"$lib" -I../rails/activesupport/lib -I../rails/actionpack/lib \
    -I../rails/actionview/lib "$ref/double_confirmation_test.rb" || echo "Failed with $lib"
done
```

The test pauses the worker after decrement and holds the adapter inside
transmit. This reverses TLC's send order while preserving the competing
checks. The original failed at assertion three with two confirmations.
The single-file substitution passed all seven assertions with no skips.

[Grail's command loop](../actioncable/channel.go) has one confirmation
writer and starts the producer after a successful write. Its model needs
to distinguish two lifetimes of the same identifier and account for
cleanup while producers are sending. The Rails replay establishes no
Grail guarantee.
