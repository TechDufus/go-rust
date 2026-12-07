#![allow(dead_code, unused_variables, unused_must_use, unreachable_code)]

use std::collections::HashSet;
use std::fmt::Debug;
use std::future::Future;
use std::marker::PhantomData;
use std::mem::MaybeUninit;
use std::pin::Pin;
use std::task::{Context, Poll};

// --- E0308 helpers & tests ---

fn take_never(_: !) {}
fn e0308_never() {
    let _: ! = "hello";
    take_never(1);
    // valid look-alikes
    let _: i32 = return;
}
fn e0308_never_ok() -> ! {
    loop {}
}

struct FruA { a: i32, b: i32 }
struct FruB { x: i32 }
struct GenMachine<S> { state: S, common: i32 }
struct State1;
struct State2;
struct NoClonePerson { name: String, age: u32 }

fn e0308_struct_base(p: &NoClonePerson) {
    let b = FruB { x: 1 };
    let _ = FruA { a: 1, ..b };
    let m1 = GenMachine { state: State1, common: 1 };
    let _: GenMachine<State2> = GenMachine { state: State2, ..m1 };
    let _ = NoClonePerson { name: String::new(), ..p.clone() };
    // valid look-alike
    let a = FruA { a: 1, b: 2 };
    let _ = FruA { a: 3, ..a };
}

struct Fat<T: ?Sized> { ptr: T }
struct BadDst<T: ?Sized>(Box<T>, T);
struct Wrap<T>(T);

fn e0308_unsizing() {
    let f1: &Fat<[isize]> = &Fat { ptr: [1, 2, 3] };
    let _f2: &Fat<[isize; 3]> = f1;
    let b1: BadDst<[u8; 1]> = BadDst(Box::new([2]), [3]);
    let _b2: &BadDst<[u8]> = &b1;
    let _cl = || {
        if false {
            return Wrap(0);
        }
        Wrap(())
    };
    // valid look-alikes
    let ok1: &Fat<[isize]> = &Fat { ptr: [1, 2] };
    let _ = ok1;
    let _ok2: Box<[u8]> = Box::new([1u8, 2, 3]);
}

fn plain_fn() {}
extern "C" fn c_fn() {}
fn take_rust_fn(_: extern "Rust" fn()) {}
fn take_box_opt(_: Box<Option<State1>>) {}
fn take_mut_ptr(_: *mut u8) {}

fn e0308_fn_and_ptr(opt_fn: Option<fn(i32)>, safe_fn: fn(i32)) -> Option<unsafe fn(i32)> {
    let cl = |_: u8, _: u8| {};
    let _: fn(i32) = cl;
    let _: &fn() = &plain_fn;
    take_rust_fn(c_fn);
    let o: Option<&str> = None;
    let _ = o.unwrap_or(|| "x");
    take_box_opt(None);
    take_mut_ptr(std::ptr::null());
    // valid look-alikes
    let _ok_u: unsafe fn(i32) = safe_fn;
    let _ok_b: Box<*const i32> = Box::new(&1);
    let _ok_o = o.unwrap_or("x");
    opt_fn
}

struct WithDef<W = usize, X = Vec<W>>(W, X);
fn e0308_default_generics() {
    let mut b: WithDef<usize> = WithDef(5, vec![1, 2]);
    let c: WithDef<usize, String> = WithDef(1, String::new());
    b = c;
}

mod shadow_mod {
    pub struct PubTy;
    impl PubTy { fn m(&self) {} }
    pub trait VisTr { fn m(&self) -> bool { true } }
    impl VisTr for PubTy {}
}
struct ShadowX { x: () }
trait ShadowTr { fn foo(&mut self) -> &mut (); }
impl ShadowTr for ShadowX { fn foo(&mut self) -> &mut () { &mut self.x } }
impl ShadowX { fn foo(&mut self) -> &mut Self { self } }

use shadow_mod::VisTr;
fn e0308_method_shadow() {
    let mut x = ShadowX { x: () };
    *x.foo() = ();
    let _: () = shadow_mod::PubTy.m();
}

fn e0308_apit_ret(x: impl Debug) -> String {
    x
}
fn e0308_apit_two(x: impl Debug, y: impl Debug) {
    let mut a = x;
    a = y;
    let () = x;
}

async fn af_one() {}
async fn af_two() {}
fn take_two_futs<F: Future<Output = ()>>(_: F, _: F) {}
async fn e0308_async_ret() -> Result<(), i32> {
    af_one().await
}
fn e0308_async_calls() {
    take_two_futs(af_one(), af_two());
    let _ = std::mem::size_of_val(af_one());
}

const CONST_TUP: (isize, isize) = (1, 2);
fn e0308_patterns<const N: usize, const M: usize>(arr: [u32; N], mr: &mut i32) -> [u8; M] {
    let &y = mr;
    let _ = y;
    match arr {
        [1, 2] => {}
        _ => {}
    }
    match 42 {
        CONST_TUP => {}
        _ => {}
    }
    let mut bytes = [97u8, 98u8];
    match &mut bytes {
        b"ab" => {}
        _ => {}
    }
    match (0, 1) {
        (1..) => {}
    }
    let (mut a, mut b) = (&0, &0);
    (a, b) = &(1, 2);
    match Some("hi") {
        None::<isize> => {}
        _ => {}
    }
    let res: Result<Option<String>, ()> = Ok(None);
    assert_eq!(Ok(Some("hi")), res);
    // valid look-alikes
    let &mut ok_m = mr;
    let _ = ok_m;
    match &42 {
        0..=50 => {}
        _ => {}
    }
    let (mut p, mut q) = (0, 0);
    (p, .., q) = (1, 2, 3);
    let _ = (p, q);
    [0; N]
}

fn ok_const_arr<const N: usize>(x: [u8; N]) -> [u8; N] { x }

// --- E0282 / E0283 / E0284 helpers & tests ---

fn need_const<const N: usize>() {}
fn ret_const_arr<const N: usize>(_: &str) -> [usize; N] { [0; N] }
struct DefConst<const N: u32 = 2>;
impl<const N: u32> DefConst<N> { fn mk() -> Self { loop {} } }

fn e0284_const_unconstrained() {
    need_const();
}
fn e0284_const_ret() {
    let _ = ret_const_arr("hi");
}
fn e0284_const_default() {
    let _ = DefConst::mk();
}
fn e0284_parse() {
    "".parse();
}
fn ok_const_generics() {
    need_const::<3>();
    let _: [usize; 4] = ret_const_arr("hi");
    let _ = ok_const_arr([1u8, 2]);
    let _ = "12".parse::<i32>();
}

fn with_cl<F, A, B>(_: F) where F: FnOnce(A, B) {}
fn take_sized(_: impl Sized) {}
fn make_t<T>() -> T { loop {} }
fn make_ref<T>() -> &'static T { loop {} }
fn gen_item<A>() -> A { loop {} }

fn e0282_closure_wild() {
    let _ = |_| {};
}
fn e0282_closure_vec() {
    let _ = |_: Vec<_>| {};
}
fn e0282_closure_arg() {
    with_cl(|_x: u32, _y| {});
}
fn e0282_closure_empty_arr() {
    take_sized(|| []);
}
fn e0282_fmt_empty_arr() {
    println!("{:?}", []);
}
fn e0282_raw_ptr_method() {
    let p = &1u32 as *const u32;
    unsafe { let _a: i32 = (p as *const _).read(); }
}
fn e0282_deref_late() {
    let ptr = make_t();
    let _v = unsafe { *ptr };
    let _: *const u8 = ptr;
}
fn e0282_ref_pat() {
    let &v = make_ref();
}
fn e0282_channel() {
    std::sync::mpsc::channel();
}
fn e0282_fn_item() {
    gen_item;
}

trait BoundTr {}
impl BoundTr for String {}
struct OtherBound;
impl BoundTr for OtherBound {}
fn take_bounded<T: BoundTr>(_: T) {}
fn take_impl_clone(_: impl Clone) {}

trait MultiTr<T> { fn mm(self, _: i32) -> T; }
struct MultiS;
impl MultiTr<i32> for MultiS { fn mm(self, _: i32) -> i32 { 0 } }
impl MultiTr<u32> for MultiS { fn mm(self, _: i32) -> u32 { 0 } }

trait QAmbig<T> { fn qm() {} }
impl QAmbig<i32> for MultiS {}
impl QAmbig<u32> for MultiS {}

fn e0283_default_bounded() {
    take_bounded(Default::default());
}
fn e0283_impl_clone() {
    take_impl_clone(make_t());
}
fn e0283_multi_impl() {
    MultiS.mm(1);
}
fn e0283_qself_ambig() {
    <MultiS as QAmbig<_>>::qm();
}

fn ok_inference_lookalikes() {
    let f = |x| x + 1i32;
    let _ = f(2);
    let _ = vec![1, 2].into_iter().map(|x| x + 1).collect::<Vec<_>>();
    let (tx, rx) = std::sync::mpsc::channel();
    let _ = tx.send(1i32);
    let _ = rx;
    take_bounded(String::default());
    let _: i32 = MultiS.mm(1);
}

// --- E0599 helpers & tests ---

trait HasAssocTy {
    type Assoc;
    fn check_assoc();
}
impl HasAssocTy for () {
    type Assoc = State1;
    fn check_assoc() {
        let _ = Self::Assoc;
        let _ = <Self>::Assoc();
    }
}
fn e0599_param_assoc<T: Iterator>() {
    T::Item;
}

trait SuperA { fn a(&self) {} }
trait MidB: SuperA { fn b(&self) {} }
trait SubC: MidB { fn c(&self) {} }
struct ImplAll;
impl SuperA for ImplAll {}
impl MidB for ImplAll {}
impl SubC for ImplAll {}
impl ImplAll { fn struct_only(&self) {} }

trait BoxSelfTr { fn bx_m(self: Box<Self>); }
impl BoxSelfTr for isize { fn bx_m(self: Box<isize>) {} }

trait ExtraDynTr { fn extra_m(&self) {} }
impl ExtraDynTr for Box<dyn SuperA> {}

fn e0599_dyn_and_assoc() {
    let _ = <&[u32]>::iter;
    let v = vec![1, 2];
    let _ = Vec::contains(&v, &1);
    let sub: &dyn SubC = &ImplAll;
    let mid: &dyn MidB = sub;
    mid.c();
    let boxed: Box<dyn SuperA> = Box::new(ImplAll);
    boxed.struct_only();
    (&5isize as &dyn BoxSelfTr).bx_m();
    // valid look-alikes
    sub.a();
    boxed.extra_m();
    let bx: Box<dyn BoxSelfTr> = Box::new(5isize);
    bx.bx_m();
}

trait SelfDefTr {
    fn bad_self(&self) {
        self.no_such_method();
    }
}
trait GoodRefSelfTr where for<'a> &'a Self: IntoIterator {
    fn ok_self(&self) {
        let _ = self.into_iter();
    }
}

struct CtorHolder<T> { bar: T }
struct TupleCtor();
impl TupleCtor { fn m(&self) {} }

fn e0599_fn_ptr_range_future(cx: &mut Context<'_>) {
    let h = CtorHolder { bar: TupleCtor };
    h.bar.m();
    let x = 1u8;
    let p: *const u8 = &x;
    let _ = p.to_string();
    let _ = (..4).rev();
    af_one().nope();
    let fut = af_one();
    let _ = fut.poll(cx);
    // valid look-alike
    let _ = p.is_null();
}

struct PinS;
impl PinS {
    fn x(self: Pin<&mut Self>) {}
    fn y(self: Pin<&Self>) {}
    fn assoc_only() {}
}

struct MyIter;
impl Iterator for MyIter {
    type Item = i32;
    fn next(&mut self) -> Option<i32> { None }
}

trait BlanketNeedDef { fn b_def(&self) {} }
impl<T: Default> BlanketNeedDef for T {}
struct NoDefault;

trait NeedBar { fn need_bar(&self) {} }
struct GenNeedBar<T>(T);
impl<T: Default + NeedBar> NeedBar for GenNeedBar<T> {}
impl<T> GenNeedBar<T> {
    fn call_bad(&self) {
        self.need_bar();
    }
}

trait RefSliceTr { fn rs_ref(&self); fn rs_val(self); }
impl<'a> RefSliceTr for &'a [i32] { fn rs_ref(&self) {} fn rs_val(self) {} }

fn e0599_more<T: Clone>(opt: Option<T>, hs: &HashSet<T>, opt_ref: Option<&i32>) {
    let _ = opt.cloned();
    let _ = Some(42).as_deref();
    let _ = hs.is_subset(hs);
    let mu: MaybeUninit<PinS> = MaybeUninit::new(PinS);
    mu.assoc_only();
    Pin::new(&PinS).x();
    Pin::new(&mut PinS).y();
    Box::new(PinS).assoc_only();
    let _ = (&NoDefault).partial_cmp(&NoDefault);
    NoDefault.b_def();
    let _ = MyIter.iter();
    let v = vec![1i32];
    v.rs_ref();
    // valid look-alikes
    let _ = opt_ref.cloned();
    v.rs_val();
}

fn e0599_apit(x: impl SuperA) {
    x.b();
    // valid look-alike
    x.a();
}

fn main() {}
