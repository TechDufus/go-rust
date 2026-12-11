// `match .. { .. }.map_err(|e| ..)` returning a different error type: the
// match keeps its own Err type; only Ok carries over from the expected Result
// (crossbeam-channel Sender::send).
#[derive(Debug)]
enum TimeoutErr<T> {
    Timeout(T),
    Disconnected(T),
}
#[derive(Debug)]
struct SendErr<T>(T);

enum Flavor {
    A,
    B,
}

fn inner<T>(msg: T, fail: bool) -> Result<(), TimeoutErr<T>> {
    if fail {
        Err(TimeoutErr::Disconnected(msg))
    } else {
        Ok(())
    }
}

fn send<T>(f: &Flavor, msg: T, fail: bool) -> Result<(), SendErr<T>> {
    match f {
        Flavor::A => inner(msg, fail),
        Flavor::B => inner(msg, fail),
    }
    .map_err(|err| match err {
        TimeoutErr::Disconnected(m) => SendErr(m),
        TimeoutErr::Timeout(_) => unreachable!(),
    })
}

fn main() {
    println!("{:?}", send(&Flavor::A, 5i32, false));
    println!("{:?}", send(&Flavor::B, 7i32, true));
}
