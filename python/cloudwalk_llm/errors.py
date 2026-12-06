class LlmServerError(Exception):
    """The server answered, but not with a completion."""

    def __init__(self, message: str, status: int | None = None, body: str = ""):
        super().__init__(message)
        self.status = status
        self.body = body

    @classmethod
    def from_status(cls, server: str, status: int, body: str) -> "LlmServerError":
        return cls(f"{server} returned status {status}: {body}", status=status, body=body)
