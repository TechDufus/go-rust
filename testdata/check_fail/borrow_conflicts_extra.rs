// Borrow & move conflict rules (E0382, E0499, E0502, E0505, E0506, E0521)
// plus valid look-alikes that must stay accepted.
#![allow(dead_code, unused_variables, unused_mut, unused_assignments, path_statements, dropping_references)]

use std::collections::BinaryHeap;
use std::error::Error;
use std::marker::PhantomData;
use std::pin::Pin;

// --- E0382: non-Copy ranges, Pin<&mut T>, derived Copy bounds, &mut moves, FnOnce, FRU, match ---

fn e0382_range() {
    let r = 0..10;
    let _r2 = r;
    let _x = r.start;
}

fn e0382_pin_mut() {
    let mut x = 1u32;
    let p = Pin::new(&mut x);
    let _ = p.get_mut();
    let _ = p.get_mut();
}

#[derive(Clone, Copy)]
struct DerivedCopy<T>(u32, PhantomData<T>);

fn e0382_derived_copy_noncopy_arg<T>(x: DerivedCopy<T>) {
    drop(x);
    drop(x);
}

fn e0382_mut_ref_block_stmt(r: &mut (i32,)) {
    { r };
    r.0 = 2;
}

fn generic_take<T>(_: T) {}

fn e0382_mut_ref_generic(r: &mut (i32,)) {
    generic_take(r);
    r.0 = 2;
}

fn e0382_mut_ref_for_loop(v: &mut Vec<i32>) {
    for _ in v {}
    for _ in v {}
}

fn e0382_fnonce_param<F: FnOnce()>(f: F) {
    f();
    f();
}

fn e0382_move_closure_macro() {
    let s = String::from("hi");
    let _ = move || { println!("{}", s); };
    println!("{}", s);
}

struct Pair {
    copy_f: i32,
    owned_f: String,
    other_f: String,
}

fn e0382_fru_partial(p: Pair) {
    let _a = Pair { other_f: String::new(), ..p };
    let _b = Pair { other_f: String::new(), ..p };
}

fn e0382_array_match(a: [String; 3]) {
    match a { [_, _, _x] => {} }
    match a { [.., _y] => {} }
}

fn e0382_closure_expr_stmt<T>(t: T) {
    let _ = || { t; t; };
}

// --- E0499: dyn Trait, Drop temporaries, match ergonomics, precise closures, loops, &'a mut self ---

trait DynMut {
    fn f1(&mut self) -> &();
    fn f2(&mut self);
}

fn e0499_dyn_mut_twice(x: &mut dyn DynMut) {
    let y = x.f1();
    x.f2();
    drop(y);
}

fn e0499_peek_mut_drop_temp(heap: &mut BinaryHeap<i32>) {
    match heap.peek_mut() {
        Some(_) => { heap.pop(); }
        None => (),
    }
}

fn e0499_match_ergonomics_option() {
    let mut opt = Some(String::from("a"));
    let bar = &mut opt;
    match bar {
        Some(baz) => {
            bar.take();
            drop(baz);
        }
        None => (),
    }
}

struct Point { x: i32, y: i32 }
struct Wrap { p: Point }

fn e0499_closure_multilevel_path() {
    let mut w = Wrap { p: Point { x: 1, y: 2 } };
    let mut c = || { w.p.x += 1; };
    let r = &mut w.p.x;
    c();
    *r = 5;
}

fn e0499_loop_stored_mut_borrow() {
    let mut x = 1;
    let mut v = vec![];
    loop {
        v.push(&mut x);
    }
}

struct SelfLock<'a>(&'a i32);
impl<'a> SelfLock<'a> {
    fn lock(&'a mut self) {}
}

fn e0499_self_lifetime_lock() {
    let n = 1;
    let mut s = SelfLock(&n);
    s.lock();
    s.lock();
}

// --- E0502: overloaded IndexMut, unions, closure call args, min-capture, &mut method, clone-on-ref ---

fn e0502_vec_index_mut_assign() {
    let mut v = vec![1, 2];
    let q = &v[0];
    v[0] = 5;
    println!("{}", q);
}

#[derive(Clone, Copy)]
union MyUnion { a: u32, b: i32 }

fn e0502_union_fields() {
    unsafe {
        let mut u = MyUnion { a: 1 };
        let r1 = &mut u.a;
        let r2 = &u.b;
        println!("{} {}", r1, r2);
    }
}

fn e0502_closure_call_with_borrowed_capture() {
    let mut bx = Box::new(1i32);
    let mut f = |r: &i32| {
        bx = Box::new(*bx + *r);
    };
    f(&*bx);
}

fn e0502_mut_method_on_mut_ref(v: &mut Vec<i32>) {
    let r = &v;
    v.swap(0, 1);
    let _ = r;
}

fn e0502_std_shared_self_nested() {
    let mut v = vec![0, 1];
    v.get({
        v.push(2);
        0
    });
}

fn e0502_closure_min_capture() {
    let mut p = Point { x: 1, y: 2 };
    let mut c = || {
        p.x += 1;
        let _ = &p;
    };
    let r = &p;
    c();
    let _ = r;
}

struct S;
impl S {
    fn bar(&self) {}
    fn qux(&mut self) {}
    fn e0502_self_closure(&mut self) {
        let c = || { self.bar(); };
        self.qux();
        c();
    }
}

// --- E0505: move while borrowed (overloaded index, unop, for-iter, Box deref, &mut base, clone-on-ref) ---

fn e0505_move_while_closure_borrows() {
    let mut v = vec![1];
    let mut f = || v.push(2);
    let _w = v;
    f();
}

fn e0505_move_box_deref() {
    let a = Box::new(Box::new(2));
    let b = &a;
    let _z = *a;
    let _ = b;
}

fn e0505_move_mut_base_ptr(t0: &mut i32) {
    let p = &*t0;
    let t1 = t0;
    *t1 = 22;
    let _ = p;
}

fn e0505_for_iter_borrowed() {
    let v = vec![1, 2, 3];
    let el = &v[0];
    for _ in v {
        println!("{}", el);
    }
}

struct NoClone;

fn e0505_clone_on_ref(x: NoClone) {
    let a = &x;
    let b = a.clone();
    drop(x);
    let _ = b;
}

// --- E0506: slice tail ref, IIFE borrow, out-param loan storage, explicit reborrow ---

fn e0506_slice_pat_tail() {
    let mut a = [1, 2, 3, 4];
    let t = match a {
        [1, 2, ref tail @ ..] => tail,
        _ => unreachable!(),
    };
    a[2] = 0;
    let _ = t[0];
}

fn e0506_iife_borrow() {
    let mut s = String::from("hi");
    let r = (|| &s)();
    s = String::from("bye");
    println!("{}", r);
}

fn save_ref<'a>(r: &'a i32, to: &mut [&'a i32]) {
    to[0] = r;
}

fn e0506_out_param_loan() {
    let init = 0;
    let mut v = 1;
    let mut out = [&init];
    save_ref(&v, &mut out);
    v = 3;
    println!("{}", out[0]);
}

// --- E0521: higher-ranked closure escape, move closure self-ref, non-'static param escape ---

fn with_hrtb<F: FnOnce(&i32)>(f: F) {
    let x = 3;
    f(&x);
}

fn e0521_hrtb_closure_escape() {
    let mut slot = None;
    with_hrtb(|y| slot = Some(y));
}

fn e0521_explicit_ref_closure_param() {
    let mut v: Vec<&i32> = Vec::new();
    let mut f = |x: &i32| {
        v.push(x);
    };
    let n = 1;
    f(&n);
}

fn e0521_move_closure_self_ref() {
    let a = 0;
    let mut b = None;
    let _ = move || {
        b = Some(&a);
    };
}

fn require_static<T: 'static>(_: T) {}

fn e0521_non_static_param_to_static<'a>(x: &'a u8) {
    let c = move || x;
    require_static(c);
}

fn e0521_dyn_error_is<T: Error + 'static>(err: &dyn Error) -> bool {
    err.is::<T>()
}

// --- VALID LOOK-ALIKES (must ALL compile with zero errors!) ---

fn ok_range_to_copy() {
    let r = ..10;
    let _ = (r, r);
}

fn ok_pin_shared_copy() {
    let x = 1;
    let p = Pin::new(&x);
    let _ = (p, p);
}

fn ok_mut_ref_reborrow(r: &mut i32) {
    fn take_mut(_: &mut i32) {}
    take_mut(r);
    let r2: &mut i32 = r;
    *r2 = 1;
    *r = 2;
}

fn ok_fru_copy_only(p: Pair) {
    let _a = Pair { owned_f: String::new(), other_f: String::new(), ..p };
    let _b = Pair { owned_f: String::new(), other_f: String::new(), ..p };
}

fn ok_array_match_disjoint(a: [String; 3]) {
    match a { [_, _, _x] => {} }
    match a { [_y, _, _] => {} }
}

fn ok_closure_disjoint_fields() {
    let mut w = Wrap { p: Point { x: 1, y: 2 } };
    let mut c = || { w.p.x += 1; };
    let r = &mut w.p.y;
    c();
    *r = 5;
}

fn ok_for_collect_cloned() {
    let mut f = vec![1, 2];
    for x in f.iter().cloned().collect::<Vec<i32>>() {
        f.push(x);
    }
}

fn ok_two_phase_shared_arg() {
    struct R;
    impl R {
        fn get(&self) -> &i32 { &3 }
        fn insert(&mut self, _: i32) {}
    }
    let mut r = R;
    let p = r.get();
    r.insert(*p + 1);
}

fn ok_loop_rebound_mut_ptr() {
    struct Node { val: i32, next: Option<Box<Node>> }
    fn walk(mut cur: &mut Node) -> Vec<&mut i32> {
        let mut out = vec![];
        loop {
            out.push(&mut cur.val);
            if let Some(n) = cur.next.as_mut() {
                cur = n;
            } else {
                return out;
            }
        }
    }
    let _ = walk;
}

fn ok_free_lifetime_closure<'a, F: FnOnce(&'a i32)>(_: F) {}

fn ok_hrtb_vs_free_lt() {
    let mut slot = None;
    ok_free_lifetime_closure(|y| slot = Some(y));
    let mut v = vec![];
    let mut f = |x| { v.push(x); };
    let n = 1;
    f(&n);
}

fn ok_move_closure_local_ref() {
    let a = 0;
    let _ = move || {
        let mut b = None;
        b = Some(&a);
    };
}

fn ok_non_move_closure_outer_ref() {
    let a = 0;
    let mut b = None;
    let _ = || {
        b = Some(&a);
    };
}

fn ok_dyn_error_static<T: Error + 'static>(err: &(dyn Error + 'static)) -> bool {
    err.is::<T>()
}

fn main() {}
