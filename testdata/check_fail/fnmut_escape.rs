// Escaping captured variables from `FnMut` closure bodies,
// together with valid `FnOnce` and shared-borrow look-alikes.

use core::future::Future;

struct Foo;
impl Foo {
    fn mutate(&mut self) {}
}

struct WithDrop;
impl Drop for WithDrop {
    fn drop(&mut self) {}
}

struct Pair {
    a: i32,
}

fn take_fn_mut<T>(_: impl FnMut() -> T) {}
fn take_fn_once<T>(_: impl FnOnce() -> T) {}
async fn take_async_mut<T: Future<Output = ()>>(_: impl FnMut() -> T) {}

// --- Errors ---

fn err_direct_mut_ref() {
    let mut x = 0;
    let _ = || &mut x;
    let _ = || {
        return &mut x;
    };
}

fn err_field_mut_ref() {
    let mut p = Pair { a: 0 };
    let _ = || &mut p.a;
}

fn err_nested_closure_mut() {
    let mut x = 0;
    let _ = || {
        || {
            let _y = &mut x;
        }
    };
}

fn err_nested_closure_vec_push() {
    let mut v: Vec<()> = Vec::new();
    let _ = || {
        || {
            v.push(());
        }
    };
}

fn err_move_async_mut() {
    let mut f = Foo;
    let _ = take_async_mut(move || async {
        f.mutate();
    });
}

fn err_move_nested_move_borrowing_local() {
    let mut vec: Vec<i32> = Vec::new();
    let _c = move || {
        vec.clear();
        let mut iter = vec.iter();
        move || iter.next()
    };
}

fn err_fnmut_param() {
    let mut x = 0;
    take_fn_mut(|| &mut x);
}

struct X;
fn err_iter_flat_map<'a>(bar: &'a X) -> impl Iterator<Item = ()> + 'a {
    Some(()).iter().flat_map(move |()| {
        Some(()).iter().map(|()| {
            bar;
        })
    })
}

// --- Valid look-alikes (must NOT error) ---

fn ok_shared_ref() {
    let x = 0;
    let _ = || &x;
    let _ = || {
        || {
            let _ = &x;
        }
    };
}

fn ok_fnonce_contexts(o: Option<i32>, om: Option<&mut i32>, r: &mut ()) {
    let mut x = 0;
    take_fn_once(|| &mut x);
    let _ = o.map(|_| &mut x);
    let _ = om.unwrap_or_else(|| &mut x);
    let s = String::new();
    let _ = || {
        drop(s);
        &mut x
    };
    let d = WithDrop;
    let _ = (move || {
        d;
        &mut *r
    })();
}

fn ok_move_nested_wild(bar: &X) {
    let x = 0;
    let _ = move || {
        move || {
            let _ = x;
        }
    };
    let _ = move || {
        || {
            let _ = bar;
        }
    };
}

fn main() {}
