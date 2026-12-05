"""Helpers for planning a garden."""

def names(plants: list[Plant]) -> list[str]:
    """Returns the names of the plants."""
    return [p.name for p in plants]
