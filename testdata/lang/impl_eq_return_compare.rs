// Comparing two `impl Eq` results of one fn (rayon-core's `job_b_id == job.id()`
// with `fn id(&self) -> impl Eq { (ptr, fn) }`): `other: &Self` is the other
// value's concrete type, for tuples and derived-PartialEq structs.
struct JobRef {
    pointer: *const (),
    execute_fn: fn(*const ()),
}

fn run(_p: *const ()) {}
fn run2(_p: *const ()) {}

impl JobRef {
    fn id(&self) -> impl Eq {
        (self.pointer, self.execute_fn)
    }
}

#[derive(PartialEq, Eq)]
struct Key {
    a: u32,
    b: String,
}

fn key(a: u32, b: &str) -> impl Eq {
    Key { a, b: b.to_string() }
}

fn main() {
    let x = 5u8;
    let a = JobRef { pointer: &x as *const u8 as *const (), execute_fn: run };
    let b = JobRef { pointer: &x as *const u8 as *const (), execute_fn: run };
    let c = JobRef { pointer: std::ptr::null(), execute_fn: run2 };
    let a_id = a.id();
    println!("{} {}", a_id == b.id(), a_id == c.id());
    println!("{}", a.id() != c.id());
    println!("{} {}", key(1, "x") == key(1, "x"), key(1, "x") == key(2, "x"));
}
