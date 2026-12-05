//~ E0596
struct S {
    s: &'static String,
    v: Vec<u8>,
}
struct C {
    n: u32,
}
impl C {
    fn add(&mut self, k: u32) {
        self.n += k;
    }
    fn get(&self) -> u32 {
        self.n
    }
}
fn call_fnmut<F: FnMut()>(f: F) {
    f();
}
fn call_fn<F: Fn()>(f: F) {
    f();
}
fn by_ref(y: &String, buf: &[u8], test: &C, v: &mut Vec<u8>, st: &S) {
    y.push_str("");
    buf.iter_mut();
    test.add(2);
    let _ = test.get();
    let _ = y.len();
    v.push(1);
    st.s.push('x');
    let _ = st.v.len();
}
fn main() {
    let mut x = 0;
    let callback = || x += 1;
    callback();
    let mut y = 0;
    let mut ok = || y += 1;
    ok();
    let z = 0;
    let read = || z + 1;
    read();
    let mut w = 0;
    let moved = move || w += 1;
    moved();
    call_fnmut(|| ());
    call_fn(|| ());
    // fine: the write is to the move closure's own copy
    let mut t = 1;
    let outer = || {
        let mut inner = move || t += 1;
        inner();
    };
    outer();
    // fine: a write through a captured raw pointer
    let mut n = 0;
    let p: *mut i32 = &mut n;
    let raw = || unsafe { *p += 1 };
    raw();
    // fine: moving a capture out makes the closure FnOnce
    let mut o = Some(String::new());
    let once = || match o {
        None => {}
        Some(s) => o = Some(s),
    };
    once();
}
