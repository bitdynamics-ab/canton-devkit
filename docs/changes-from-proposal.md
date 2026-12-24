# Changes from the proposal

## LocalNet runtime status (BIT-460)

The CLI and Web UI list and detail views use Docker Compose to detect changes made outside DevKit. They retain the saved status for lifecycle transitions. If inspection fails, the list warns which instances use saved status and the detail response marks the live probe as failed. Use `localnet status --no-live` to skip inspection.

Both lists show the UI port range, excluding the database port.
