### Fixed

- A failed quota refresh preserves the latest observation and reports the failure. Concurrent reads share a provider request, and throttled reads respect the provider's retry time.
