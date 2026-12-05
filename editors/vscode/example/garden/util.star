"""Helpers for planning a garden."""

def total_spacing(plants: list[Plant]) -> int:
    """Returns the total spacing of the plants, in centimeters."""
    total = 0
    for p in plants:
        total += p.spacing
    return total

def names(plants: list[Plant]) -> list[str]:
    """Returns the names of the plants."""
    return [p.name for p in plants]
