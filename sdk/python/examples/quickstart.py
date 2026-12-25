import sys

from devsy_sdk import Client


def main() -> None:
    if len(sys.argv) != 3:
        sys.exit("usage: quickstart.py <source> <name>")
    source, name = sys.argv[1:]
    client = Client()
    workspace = client.create(
        name, source, log=lambda chunk: sys.stderr.buffer.write(chunk)
    )
    try:
        print(f"{workspace.name} is ready as {workspace.user} in {workspace.folder}")
        sys.stdout.buffer.write(client.output(name, ["uname", "-a"]))
    finally:
        client.delete(name)


if __name__ == "__main__":
    main()
