# slug

Turn a title into a URL slug.

- Letters and digits are kept, in lower case. Letters outside ASCII are kept.
- An apostrophe is dropped, so `don't` is `dont`.
- Every other run of characters becomes one `-`.
- No slug starts or ends with `-`.
