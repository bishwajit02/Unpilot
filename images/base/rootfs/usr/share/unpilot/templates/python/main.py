"""Unpilot Python template. Press Run (Ctrl+Enter) to execute this file."""


def greet(name: str) -> str:
    return f"Hello, {name}!"


def main() -> None:
    name = input("What's your name? ").strip() or "world"
    print(greet(name))


if __name__ == "__main__":
    main()
