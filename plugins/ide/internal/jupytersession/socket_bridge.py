"""Private loopback socket bridge. The Go controller owns the Jupyter protocol."""
import base64
import json
import os
import struct

import zmq


def encoded(record):
    data = json.dumps(record, separators=(",", ":")).encode("ascii")
    return struct.pack(">I", len(data)) + data


def serve():
    owner = int(os.environ["OTTO_JUPYTER_SOCKET_OWNER_PID"])
    stdin, stdout = 0, 1
    os.set_blocking(stdin, False)
    os.set_blocking(stdout, False)
    context = zmq.Context()
    poller = zmq.Poller()
    poller.register(stdin, zmq.POLLIN)
    poller.register(stdout, zmq.POLLOUT)
    sockets = {}
    channel_types = {
        "shell": zmq.DEALER,
        "iopub": zmq.SUB,
        "stdin": zmq.DEALER,
        "control": zmq.DEALER,
        "hb": zmq.REQ,
    }
    ports = {}
    identity = b""
    heartbeat_id = 0
    cursor = 0
    paused = None
    order = ("control", "stdin", "hb", "shell", "iopub")
    incoming = bytearray()
    outgoing = memoryview(encoded({"kind": "prepared", "version": zmq.__version__}))

    def make_socket(channel):
        socket = context.socket(channel_types[channel])
        socket.linger = 0
        if channel in ("shell", "stdin"):
            socket.setsockopt(zmq.IDENTITY, identity)
        if channel == "iopub":
            socket.setsockopt(zmq.SUBSCRIBE, b"")
        socket.connect(f"tcp://127.0.0.1:{ports[channel]}")
        sockets[channel] = socket
        poller.register(socket, zmq.POLLIN)

    try:
        while os.getppid() == owner:
            # A single pending egress packet preserves packet order and
            # backpressure, so the bridge does not queue unbounded notebook data.
            blocked = bool(outgoing)
            if paused != blocked:
                poller.modify(stdout, zmq.POLLOUT if blocked else 0)
                poller.modify(stdin, 0 if blocked else zmq.POLLIN)
                for socket in sockets.values():
                    poller.modify(socket, 0 if blocked else zmq.POLLIN)
                paused = blocked
            complete = len(incoming) >= 4 and len(incoming) >= 4 + struct.unpack_from(">I", incoming)[0]
            events = dict(poller.poll(0 if complete and not outgoing else 250))
            if outgoing and events.get(stdout, 0) & zmq.POLLOUT:
                try:
                    outgoing = outgoing[os.write(stdout, outgoing):]
                except BlockingIOError:
                    pass
            if stdin in events:
                try:
                    block = os.read(stdin, 65536)
                except BlockingIOError:
                    block = None
                if block == b"":
                    return
                if block:
                    incoming.extend(block)
            if outgoing:
                continue
            if len(incoming) >= 4:
                size = struct.unpack_from(">I", incoming)[0]
                if len(incoming) >= size + 4:
                    request = json.loads(incoming[4:size + 4])
                    del incoming[:size + 4]
                    kind = request["kind"]
                    if kind == "open":
                        offered = request["ports"]
                        if ports or set(offered) != set(channel_types):
                            return
                        if any(type(p) is not int or not 0 < p < 65536 for p in offered.values()):
                            return
                        if len(set(offered.values())) != 5:
                            return
                        ports = offered
                        identity = request["session"].encode("utf-8")
                        if not 0 < len(identity) <= 255:
                            return
                        for channel in channel_types:
                            make_socket(channel)
                        outgoing = memoryview(encoded({"kind": "opened"}))
                    elif kind == "send":
                        channel = request["channel"]
                        if channel not in sockets or channel == "iopub":
                            return
                        frames = [base64.b64decode(frame, validate=True)
                                  for frame in request["frames"]]
                        failed = False
                        try:
                            sockets[channel].send_multipart(frames, zmq.DONTWAIT)
                        except zmq.ZMQError:
                            failed = True
                        if channel == "hb" and not failed:
                            heartbeat_id = request["heartbeat_id"]
                        # The acknowledgement always precedes any read on this
                        # bridge that could be a reply to the newly sent request.
                        outgoing = memoryview(encoded({
                            "kind": "sent", "id": request.get("id", ""),
                            "heartbeat_id": request.get("heartbeat_id", 0),
                            "failed": failed,
                        }))
                    elif kind == "reset_hb":
                        old = sockets.pop("hb")
                        poller.unregister(old)
                        old.close()
                        heartbeat_id = 0
                        make_socket("hb")
                    elif kind == "close":
                        return
                    else:
                        return
                    if outgoing:
                        continue
            for offset in range(len(order)):
                index = (cursor + offset) % len(order)
                channel = order[index]
                socket = sockets.get(channel)
                if socket is not None and events.get(socket, 0) & zmq.POLLIN:
                    try:
                        frames = socket.recv_multipart(zmq.DONTWAIT)
                    except zmq.Again:
                        continue
                    cursor = (index + 1) % len(order)
                    outgoing = memoryview(encoded({
                        "kind": "message", "channel": channel,
                        "heartbeat_id": heartbeat_id if channel == "hb" else 0,
                        "frames": [base64.b64encode(frame).decode("ascii") for frame in frames],
                    }))
                    break
    finally:
        for socket in sockets.values():
            socket.close()
        context.destroy(linger=0)


if __name__ == "__main__":
    serve()
