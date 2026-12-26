# 0008: Steps that only one environment needs belong in a recipe file, not in werft

werft must work for anybody's setup, so its step types are general. What only one environment needs,
such as its repositories, its secrets or its checks, stays in its recipe or in `config.toml`.

Rejected: the steps of one setup built into werft, because they are true in one environment only.
