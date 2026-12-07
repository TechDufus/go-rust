use std::cell::{Cell, RefCell};
use std::marker::PhantomData;
use std::ops::Index;
use std::sync::{Mutex, RwLock};

// --- E0608: cannot index into a value of type ---
struct NoIndex;
struct HasIndex(Vec<i32>);
impl Index<usize> for HasIndex {
    type Output = i32;
    fn index(&self, i: usize) -> &i32 {
        &self.0[i]
    }
}

fn test_e0608() {
    let _ = 0u8[2]; // E0608
    let z = (10,);
    let _ = z[0]; // E0608
    let _ = ()[0]; // E0608
    let x = NoIndex;
    let _ = &x[..]; // E0608
    let h = HasIndex(vec![1, 2]);
    let _ = h[0]; // valid look-alike
}

// --- E0609 / E0615: field access on future, never, tuple, generic, private method ---
mod priv_mod {
    pub struct PrivS {
        pub a: i32,
    }
    impl PrivS {
        fn secret(&self) {}
        pub fn open(&self) {}
    }
}

async fn make_priv_s() -> priv_mod::PrivS {
    priv_mod::PrivS { a: 1 }
}

fn test_e0609_generic<T>(x: &T) {
    let _ = x.missing; // E0609
}

struct TupCtor(char, u16);

fn test_e0609(s: priv_mod::PrivS, t: (i32, i32), o: Option<i32>) {
    let _ = s.secret; // E0609 (private method, not E0615)
    let _ = s.open; // E0615 (visible method)
    let _ = t.ab; // E0609 (non-numeric tuple field)
    let _ = t.0; // valid look-alike
    let _ = make_priv_s().a; // E0609 (impl Future)
    let _ = o.kaboom; // E0609 (Option field)
    let f = TupCtor;
    let _ = f.0; // E0609 (fn item)
}

fn test_e0609_never() {
    return.is_failure; // E0609
}

// --- E0057: wrong number of arguments for closure / Fn trait ---
fn call_fn_trait<T: Fn()>(t: T) {
    t(1i32); // E0057
}

fn call_impl_fn(t: impl Fn(i32, i32)) {
    t(1i32); // E0057
    t(1i32, 2i32); // valid look-alike
}

fn ret_impl_fn() -> impl Fn() {
    || {}
}

fn test_e0057() {
    let f = |x: i32| x * 2;
    let _ = f(); // E0057
    let _ = f(1, 2); // E0057
    let _ = f(3); // valid look-alike
    (|| {})(1); // E0057
    ret_impl_fn()(1); // E0057
}

// --- E0061: wrong number of arguments for method / fn ptr / std assoc / enum variant ---
struct Pair<A, B>(Option<(A, B)>);
impl<A, B> Pair<A, B> {
    fn take_two(&self, _a: A, _b: B) {}
}

enum EVar {
    V(u8),
}
impl EVar {
    #[allow(non_snake_case)]
    fn V() {}
}

fn test_e0061(fp: fn(i32)) {
    let _ = Some(1).unwrap("extra"); // E0061
    let _ = Some(1).unwrap(); // valid look-alike
    let _ = String::with_capacity(1, 2); // E0061
    let _ = String::with_capacity(1); // valid look-alike
    let p: Pair<i32, i32> = Pair(None);
    p.take_two(1i32); // E0061
    p.take_two(1i32, 2i32); // valid look-alike
    fp(); // E0061
    fp(1); // valid look-alike
    let _ = <EVar>::V(); // E0061
}

// --- E0106: missing lifetime specifiers ---
type BadFnPtr = fn(&u8, &u8) -> &u8; // E0106
type OkFnPtr = fn(&u8) -> &u8; // valid look-alike

fn bad_fn_bound<F: Fn() -> &mut ()>(_: F) {} // E0106
fn ok_fn_bound<F: Fn(&u8) -> &u8>(_: F) {} // valid look-alike

trait SomeTr {}
fn bad_dyn_elision(_: &dyn SomeTr, _: &dyn SomeTr) -> &dyn SomeTr {
    // E0106
    todo!()
}
fn ok_dyn_elision<'a>(_: &'a dyn SomeTr) -> &dyn SomeTr {
    // valid look-alike
    todo!()
}

struct DynUnderField {
    _x: Box<dyn std::fmt::Debug + '_>, // E0106
}

fn bad_use_under() -> impl Sized + use<'_> {} // E0106

// --- E0478: lifetime bound not satisfied ---
trait Wedding<'t>: 't {}
struct Prince<'a, 'b> {
    _child: Box<dyn Wedding<'a> + 'b>, // E0478
}
struct PrinceOk<'a, 'b: 'a> {
    _child: Box<dyn Wedding<'a> + 'b>, // valid look-alike
}
struct PrinceOkStatic<'a> {
    _child: Box<dyn Wedding<'a> + 'static>, // valid look-alike
}

pub trait GatStatic {
    type Y<'a: 'static>;
}
impl GatStatic for () {
    type Y<'a> = &'a (); // E0478
}
struct BadGat<'a, T: GatStatic> {
    _f: <T as GatStatic>::Y<'a>, // E0478
}
struct OkGat<T: GatStatic> {
    _f: <T as GatStatic>::Y<'static>, // valid look-alike
}

// --- E0491: reference has longer lifetime than data it references ---
struct Nom<'a>(&'a i32);
trait AssocTr<'a, 'b> {
    type Out;
}
impl<'a, 'b> AssocTr<'a, 'b> for usize {
    type Out = &'a Nom<'b>; // E0491
}
impl<'a, 'b: 'a> AssocTr<'a, 'b> for u32 {
    type Out = &'a Nom<'b>; // valid look-alike
}
trait Hold<T> {}
fn bad_bound_ref<'a, F: Hold<&'static &'a ()>>() {} // E0491
fn ok_param_ref<'a, 'b>(_: &'a &'b i32) {} // valid look-alike

// --- E0373: escaping async block / block closure / iterator closure ---
fn bad_async_box() -> Box<impl std::future::Future<Output = u32>> {
    let x = 0u32;
    Box::new(async { x }) // E0373
}
fn ok_async_move() -> Box<impl std::future::Future<Output = u32>> {
    let x = 0u32;
    Box::new(async move { x }) // valid look-alike
}
fn bad_block_closure() {
    let _f = {
        let x = 0;
        || x // E0373
    };
    let _ok = {
        let x = 0;
        move || x // valid look-alike
    };
}
fn bad_iter_closure<'a>(v: &'a [String], prefix: &'a str) -> impl Iterator<Item = &'a str> {
    v.iter().filter(|s| s.starts_with(prefix)).map(|s| s.as_str()) // E0373
}
fn ok_iter_closure<'a>(v: &'a [String], prefix: &'a str) -> impl Iterator<Item = &'a str> {
    v.iter().filter(move |s| s.starts_with(prefix)).map(|s| s.as_str()) // valid look-alike
}

// --- E0700: RPIT member constraint / nested impl Trait ---
trait Cap<'a> {}
impl<T> Cap<'_> for T {}
fn bad_ambig_rpit<'a, 'b, 'c>(s: &'a u8) -> impl Cap<'b> + Cap<'c>
where
    'a: 'b,
    'a: 'c,
{
    s // E0700
}
fn ok_ordered_rpit<'a, 'b, 'c>(s: &'a u8) -> impl Cap<'b> + Cap<'c>
where
    'a: 'b,
    'b: 'c,
{
    s // valid look-alike
}
fn bad_nested_fut<'s: 's>(s: &'s str) -> impl std::future::Future<Output = impl Sized> {
    async move {
        let _s = s;
    } // E0700
}

// --- E0309: parameter type may not live long enough ---
struct View<A>(A);
trait Data {
    type Elem;
}
impl<'a, A> Data for View<&'a A> {
    type Elem = A;
}
fn bad_where_wf<'a, T>()
where
    <View<&'a T> as Data>::Elem: Sized, // E0309
{
}
fn ok_where_wf<'a, T: 'a>()
where
    <View<&'a T> as Data>::Elem: Sized, // valid look-alike
{
}
trait MyProj<'a> {
    type Output;
}
fn need_outlives<'a, T: 'a>() -> &'a () {
    &()
}
fn bad_proj_call<'a, T: MyProj<'a>>() -> &'a () {
    need_outlives::<T::Output>() // E0309
}
fn ok_proj_call<'a, T: MyProj<'a>>() -> &'a ()
where
    <T as MyProj<'a>>::Output: 'a,
{
    need_outlives::<T::Output>() // valid look-alike
}

// --- E0599: non-Deref std wrappers, write! without Write, &dyn Trait.as_ref ---
struct Inner;
impl Inner {
    fn ping(&self) {}
}
trait PlainDyn {}
impl PlainDyn for String {}

fn test_e0599() {
    let rc = RefCell::new(Inner);
    rc.ping(); // E0599
    let mx = Mutex::new(Inner);
    mx.ping(); // E0599
    let rw = RwLock::new(Inner);
    rw.ping(); // E0599
    let mut buf = String::new();
    let _ = write!(buf, "hi"); // E0599
    let s = String::new();
    let d: &dyn PlainDyn = &s;
    let _ = d.as_ref(); // E0599
    let b: Box<dyn PlainDyn> = Box::new(String::new());
    let _ = b.as_ref(); // valid look-alike
}

// --- E0283 / E0284 / E0282: inference ambiguity & type annotations needed ---
trait DupLt<'a> {}
fn bad_dup_lt<'a, 'b, T>(_: T)
where
    T: DupLt<'a>,
    T: DupLt<'b>, // E0283
{
}
fn ok_same_lt<'a, T>(_: T)
where
    T: DupLt<'a>,
    T: DupLt<'a>, // valid look-alike
{
}
fn test_infer_e0283() {
    let idx = 0u8;
    let _ = [1, 2, 3][idx.into()]; // E0283
    let _ = [1, 2, 3][usize::from(idx)]; // valid look-alike
}
fn test_infer_e0284() {
    let _: f64 = 0.01f64 * 1i16.into(); // E0284
}
fn test_infer_e0282(v: &mut Vec<i32>, i: u32) {
    let _ = v.get_mut(i as _); // E0282
    let _ = v.get_mut(i as usize); // valid look-alike
}
fn bad_phantom_rpit() -> PhantomData<impl Sized> {
    PhantomData // E0282
}
fn ok_phantom() -> PhantomData<i32> {
    PhantomData // valid look-alike
}

// --- E0308: unconstrained associated type & coercion block tail ---
trait AssocOnly {
    type Assoc;
}
fn bad_assoc_ret<T: AssocOnly>(x: T::Assoc) -> u32 {
    x // E0308
}
fn ok_assoc_ret<T: AssocOnly<Assoc = u32>>(x: T::Assoc) -> u32 {
    x // valid look-alike
}
fn test_coercion_e0308() {
    let bx = Box::new(1i32);
    let _: &i32 = &bx; // valid look-alike
    let _: &i32 = &{ bx }; // E0308
    let _: &str = &{ String::from("ok") }; // valid look-alike
    let _: &[i32] = &Box::new([1, 2]); // E0308
    let _: &[i32] = &vec![1, 2]; // valid look-alike
}

// --- E0597: invariant Cell & struct-capture lifetimes ---
type DoubleCell<A> = Cell<(A, A)>;
fn make_cell<'b>(_x: &'b u32) -> Cell<(&'static u32, &'b u32)> {
    panic!()
}
struct CapturePair<'a, 'b: 'a> {
    _p: &'a mut &'b i32,
    _y: &'b i32,
}
fn test_e0597() {
    let b = 44u32;
    let _x: DoubleCell<_> = make_cell(&b); // E0597

    let x = 1;
    let mut p = &x;
    {
        let y = 2;
        let _c = CapturePair { _p: &mut p, _y: &y }; // E0597
    }
    let _ = *p;
}

fn main() {}
