// `let result = SharedOption::default()` for `type SharedOption<T> =
// Arc<Mutex<Option<T>>>`: T comes only from a later use (the handle's field),
// and the alias's default builds the whole Arc<Mutex<None>> (crossbeam-utils).
use std::sync::{Arc, Mutex};

type SharedOption<T> = Arc<Mutex<Option<T>>>;

struct Handle<T> {
    result: SharedOption<T>,
}

impl<T> Handle<T> {
    fn join(self) -> T {
        self.result.lock().unwrap().take().unwrap()
    }
}

fn spawn<F: FnOnce() -> T, T>(f: F) -> Handle<T> {
    let result = SharedOption::default();
    {
        let result = Arc::clone(&result);
        let v = f();
        *result.lock().unwrap() = Some(v);
    }
    Handle { result }
}

fn main() {
    let h = spawn(|| String::from("done"));
    println!("{}", h.join());
    let h2 = spawn(|| [7u64; 4]);
    println!("{:?}", h2.join());
}
