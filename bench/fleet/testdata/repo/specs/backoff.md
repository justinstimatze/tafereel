# backoff

How long to wait before trying a failed request again.

- The first retry waits 1 second, and each one after waits twice as long as
  the one before: 1s, 2s, 4s, 8s.
- No wait is ever longer than 30 seconds. The proxy in front of the service
  drops a connection that is quiet for longer, so a longer wait loses the
  request.
- An attempt below 1 waits nothing.
