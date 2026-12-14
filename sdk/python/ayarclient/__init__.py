"""Python SDK for the ayar settings dashboard (protocol ayar.v1).

    import asyncio, os
    from ayarclient import Client

    async def main() -> None:
        async with Client(os.environ["AYAR_URL"], os.environ["AYAR_KEY"], schema=SCHEMA,
                          cache_path="ayar-cache.json") as ayar:
            ayar.on_change(lambda keys: print("changed:", keys))
            await ayar.wait_ready(10)
            print(ayar.get("prefix", "!"))

    asyncio.run(main())
"""

from .client import (
    SUBPROTOCOL,
    VERSION,
    ActionRequest,
    AyarError,
    Client,
    FatalError,
    OfflineError,
    SetError,
    State,
    format_duration,
    parse_duration,
)

__all__ = [
    "VERSION",
    "SUBPROTOCOL",
    "State",
    "AyarError",
    "OfflineError",
    "SetError",
    "FatalError",
    "ActionRequest",
    "Client",
    "format_duration",
    "parse_duration",
]
