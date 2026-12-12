// rayon-core's JobRef: `<T as Job>::execute` as a fn pointer in a fn generic
// over T (T from the argument), and a `*const T` erased to `*const ()` and
// cast back to `*const T` before use.
trait Job {
    unsafe fn execute(this: *const ());
}

struct JobRef {
    pointer: *const (),
    execute_fn: unsafe fn(*const ()),
}

impl JobRef {
    unsafe fn new<T: Job>(data: *const T) -> JobRef {
        JobRef { pointer: data as *const (), execute_fn: <T as Job>::execute }
    }
    unsafe fn execute(self) {
        (self.execute_fn)(self.pointer)
    }
}

struct Print(u32);

impl Job for Print {
    unsafe fn execute(this: *const ()) {
        let p = &*(this as *const Print);
        println!("print {}", p.0);
    }
}

struct Twice(i64);

impl Job for Twice {
    unsafe fn execute(this: *const ()) {
        let t = &*(this as *const Twice);
        println!("twice {}", t.0 * 2);
    }
}

fn main() {
    let a = Print(7);
    let b = Twice(21);
    unsafe {
        let jobs = vec![JobRef::new(&a as *const Print), JobRef::new(&b), JobRef::new(&Print(3))];
        for j in jobs {
            j.execute();
        }
        let f: unsafe fn(*const ()) = <Twice as Job>::execute;
        f(&b as *const Twice as *const ());
    }
}
