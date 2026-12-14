// Signatures of std methods for the static checker's type inference
// (interp/std_sigs.go). Only inherent methods are listed, exactly as std
// declares them (lifetimes and bounds the checker does not use left out):
// a wrong entry rejects valid programs. Projections are not modelled.
// Every std iterator is the one type `Iter<Item>` (the checker does not
// tell adapters apart); its methods are the Iterator methods listed below.

impl<T> Vec<T> {
    fn new() -> Vec<T>;
    fn with_capacity(capacity: usize) -> Vec<T>;
    fn push(&mut self, value: T);
    fn pop(&mut self) -> Option<T>;
    fn len(&self) -> usize;
    fn is_empty(&self) -> bool;
    fn insert(&mut self, index: usize, element: T);
    fn remove(&mut self, index: usize) -> T;
    fn swap_remove(&mut self, index: usize) -> T;
    fn clear(&mut self);
    fn truncate(&mut self, len: usize);
    fn capacity(&self) -> usize;
    fn reserve(&mut self, additional: usize);
    fn append(&mut self, other: &mut Vec<T>);
    fn extend_from_slice(&mut self, other: &[T]);
    fn retain<F: FnMut(&T) -> bool>(&mut self, f: F);
    fn dedup(&mut self);
    fn split_off(&mut self, at: usize) -> Vec<T>;
    fn resize(&mut self, new_len: usize, value: T);
    fn as_slice(&self) -> &[T];
    fn as_mut_slice(&mut self) -> &mut [T];
}

impl<T> [T] {
    fn len(&self) -> usize;
    fn is_empty(&self) -> bool;
    fn first(&self) -> Option<&T>;
    fn last(&self) -> Option<&T>;
    fn first_mut(&mut self) -> Option<&mut T>;
    fn last_mut(&mut self) -> Option<&mut T>;
    fn split_first(&self) -> Option<(&T, &[T])>;
    fn split_last(&self) -> Option<(&T, &[T])>;
    fn split_first_mut(&mut self) -> Option<(&mut T, &mut [T])>;
    fn split_last_mut(&mut self) -> Option<(&mut T, &mut [T])>;
    fn split_at(&self, mid: usize) -> (&[T], &[T]);
    fn split_at_checked(&self, mid: usize) -> Option<(&[T], &[T])>;
    fn split_at_mut_checked(&mut self, mid: usize) -> Option<(&mut [T], &mut [T])>;
    unsafe fn split_at_unchecked(&self, mid: usize) -> (&[T], &[T]);
    unsafe fn split_at_mut_unchecked(&mut self, mid: usize) -> (&mut [T], &mut [T]);
    fn contains(&self, x: &T) -> bool;
    fn starts_with(&self, needle: &[T]) -> bool;
    fn ends_with(&self, needle: &[T]) -> bool;
    fn swap(&mut self, a: usize, b: usize);
    fn reverse(&mut self);
    fn fill(&mut self, value: T);
    fn to_vec(&self) -> Vec<T>;
    fn sort(&mut self);
    fn sort_unstable(&mut self);
    fn sort_by<F: FnMut(&T, &T) -> Ordering>(&mut self, compare: F);
    fn sort_unstable_by<F: FnMut(&T, &T) -> Ordering>(&mut self, compare: F);
    fn sort_by_key<K, F: FnMut(&T) -> K>(&mut self, f: F);
    fn sort_unstable_by_key<K, F: FnMut(&T) -> K>(&mut self, f: F);
    fn binary_search(&self, x: &T) -> Result<usize, usize>;
    fn rotate_left(&mut self, mid: usize);
    fn rotate_right(&mut self, k: usize);
    fn copy_from_slice(&mut self, src: &[T]);
    fn clone_from_slice(&mut self, src: &[T]);
}

impl String {
    fn new() -> String;
    fn with_capacity(capacity: usize) -> String;
    fn push(&mut self, ch: char);
    fn push_str(&mut self, string: &str);
    fn from<S>(s: S) -> String;
    fn pop(&mut self) -> Option<char>;
    fn len(&self) -> usize;
    fn is_empty(&self) -> bool;
    fn clear(&mut self);
    fn as_str(&self) -> &str;
    fn as_mut_str(&mut self) -> &mut str;
    fn insert(&mut self, idx: usize, ch: char);
    fn insert_str(&mut self, idx: usize, string: &str);
    fn remove(&mut self, idx: usize) -> char;
    fn truncate(&mut self, new_len: usize);
    fn capacity(&self) -> usize;
    fn reserve(&mut self, additional: usize);
    fn into_bytes(self) -> Vec<u8>;
    fn split_off(&mut self, at: usize) -> String;
    fn retain<F: FnMut(char) -> bool>(&mut self, f: F);
}

impl str {
    fn len(&self) -> usize;
    fn is_empty(&self) -> bool;
    fn is_ascii(&self) -> bool;
    fn is_char_boundary(&self, index: usize) -> bool;
    fn as_bytes(&self) -> &[u8];
    fn to_uppercase(&self) -> String;
    fn to_lowercase(&self) -> String;
    fn to_ascii_uppercase(&self) -> String;
    fn to_ascii_lowercase(&self) -> String;
    fn trim(&self) -> &str;
    fn trim_start(&self) -> &str;
    fn trim_end(&self) -> &str;
    fn repeat(&self, n: usize) -> String;
    fn split_at(&self, mid: usize) -> (&str, &str);
    fn contains<P>(&self, pat: P) -> bool;
    fn starts_with<P>(&self, pat: P) -> bool;
    fn ends_with<P>(&self, pat: P) -> bool;
    fn find<P>(&self, pat: P) -> Option<usize>;
    fn rfind<P>(&self, pat: P) -> Option<usize>;
    fn replace<P>(&self, from: P, to: &str) -> String;
    fn strip_prefix<P>(&self, prefix: P) -> Option<&str>;
    fn strip_suffix<P>(&self, suffix: P) -> Option<&str>;
    fn eq_ignore_ascii_case(&self, other: &str) -> bool;
}

impl<T> Option<T> {
    fn is_some(&self) -> bool;
    fn is_none(&self) -> bool;
    fn is_some_and<F: FnOnce(T) -> bool>(self, f: F) -> bool;
    fn unwrap(self) -> T;
    fn expect(self, msg: &str) -> T;
    fn unwrap_or(self, default: T) -> T;
    fn unwrap_or_else<F: FnOnce() -> T>(self, f: F) -> T;
    fn unwrap_or_default(self) -> T;
    fn map<U, F: FnOnce(T) -> U>(self, f: F) -> Option<U>;
    fn map_or<U, F: FnOnce(T) -> U>(self, default: U, f: F) -> U;
    fn and_then<U, F: FnOnce(T) -> Option<U>>(self, f: F) -> Option<U>;
    fn and<U>(self, optb: Option<U>) -> Option<U>;
    fn or(self, optb: Option<T>) -> Option<T>;
    fn or_else<F: FnOnce() -> Option<T>>(self, f: F) -> Option<T>;
    fn xor(self, optb: Option<T>) -> Option<T>;
    fn filter<P: FnOnce(&T) -> bool>(self, predicate: P) -> Option<T>;
    fn ok_or<E>(self, err: E) -> Result<T, E>;
    fn ok_or_else<E, F: FnOnce() -> E>(self, err: F) -> Result<T, E>;
    fn as_ref(&self) -> Option<&T>;
    fn as_mut(&mut self) -> Option<&mut T>;
    fn take(&mut self) -> Option<T>;
    fn replace(&mut self, value: T) -> Option<T>;
    fn insert(&mut self, value: T) -> &mut T;
    fn get_or_insert(&mut self, value: T) -> &mut T;
    fn get_or_insert_with<F: FnOnce() -> T>(&mut self, f: F) -> &mut T;
    fn zip<U>(self, other: Option<U>) -> Option<(T, U)>;
}

impl<T> Option<&T> {
    fn cloned(self) -> Option<T>;
    fn copied(self) -> Option<T>;
}

impl<T> Option<&mut T> {
    fn cloned(self) -> Option<T>;
    fn copied(self) -> Option<T>;
}

impl<T> Option<Option<T>> {
    fn flatten(self) -> Option<T>;
}

impl<T, E> Result<T, E> {
    fn is_ok(&self) -> bool;
    fn is_err(&self) -> bool;
    fn is_ok_and<F: FnOnce(T) -> bool>(self, f: F) -> bool;
    fn ok(self) -> Option<T>;
    fn err(self) -> Option<E>;
    fn unwrap(self) -> T;
    fn expect(self, msg: &str) -> T;
    fn unwrap_err(self) -> E;
    fn expect_err(self, msg: &str) -> E;
    fn unwrap_or(self, default: T) -> T;
    fn unwrap_or_else<F: FnOnce(E) -> T>(self, op: F) -> T;
    fn unwrap_or_default(self) -> T;
    fn map<U, F: FnOnce(T) -> U>(self, op: F) -> Result<U, E>;
    fn map_or<U, F: FnOnce(T) -> U>(self, default: U, f: F) -> U;
    fn map_err<G, O: FnOnce(E) -> G>(self, op: O) -> Result<T, G>;
    fn and_then<U, F: FnOnce(T) -> Result<U, E>>(self, op: F) -> Result<U, E>;
    fn or_else<G, O: FnOnce(E) -> Result<T, G>>(self, op: O) -> Result<T, G>;
    fn as_ref(&self) -> Result<&T, &E>;
    fn as_mut(&mut self) -> Result<&mut T, &mut E>;
}

impl<T> Box<T> {
    fn new(x: T) -> Box<T>;
    fn pin(x: T) -> Pin<Box<T>>;
    // On `Box<dyn Any>` (T is the trait object): `Ok(Box<U>)` when it holds a U.
    fn downcast<U>(self) -> Result<Box<U>, Box<T>>;
}

impl<P> Pin<P> {
    fn new(pointer: P) -> Pin<P>;
    unsafe fn new_unchecked(pointer: P) -> Pin<P>;
}

impl<T> Rc<T> {
    fn new(value: T) -> Rc<T>;
    // `Rc::clone(&rc)` (Clone::clone through the type path).
    fn clone(this: &Rc<T>) -> Rc<T>;
    fn downcast<U>(self) -> Result<Rc<U>, Rc<T>>;
}

impl<T> Arc<T> {
    fn new(data: T) -> Arc<T>;
    fn clone(this: &Arc<T>) -> Arc<T>;
    fn downcast<U>(self) -> Result<Arc<U>, Arc<T>>;
}

impl<T> RefCell<T> {
    fn new(value: T) -> RefCell<T>;
    fn borrow(&self) -> Ref<T>;
    fn borrow_mut(&self) -> RefMut<T>;
}

impl<T> UnsafeCell<T> {
    fn new(value: T) -> UnsafeCell<T>;
    fn get(&self) -> *mut T;
}

impl<T> MaybeUninit<T> {
    fn new(val: T) -> MaybeUninit<T>;
    fn uninit() -> MaybeUninit<T>;
    fn zeroed() -> MaybeUninit<T>;
}

impl AtomicBool {
    fn new(v: bool) -> AtomicBool;
}

impl AtomicIsize {
    fn new(v: isize) -> AtomicIsize;
}

impl AtomicUsize {
    fn new(v: usize) -> AtomicUsize;
}

impl AtomicI32 {
    fn new(v: i32) -> AtomicI32;
}

impl AtomicU32 {
    fn new(v: u32) -> AtomicU32;
}

impl AtomicI64 {
    fn new(v: i64) -> AtomicI64;
}

impl AtomicU64 {
    fn new(v: u64) -> AtomicU64;
}

impl AtomicI16 {
    fn new(v: i16) -> AtomicI16;
}

impl AtomicU16 {
    fn new(v: u16) -> AtomicU16;
}

impl AtomicI8 {
    fn new(v: i8) -> AtomicI8;
}

impl AtomicU8 {
    fn new(v: u8) -> AtomicU8;
}

// Hasher's methods, which DefaultHasher (and SipHasher) implement.
impl DefaultHasher {
    fn new() -> DefaultHasher;
    fn finish(&self) -> u64;
    fn write(&mut self, bytes: &[u8]);
}

impl SipHasher {
    fn new() -> SipHasher;
    fn finish(&self) -> u64;
    fn write(&mut self, bytes: &[u8]);
}

// (atomic::Ordering is not cmp::Ordering: orderings are left generic.)
impl<T> AtomicPtr<T> {
    fn new(p: *mut T) -> AtomicPtr<T>;
    fn load<O>(&self, order: O) -> *mut T;
    fn store<O>(&self, p: *mut T, order: O);
    fn swap<O>(&self, p: *mut T, order: O) -> *mut T;
    fn compare_exchange<O, P>(&self, current: *mut T, new: *mut T, success: O, failure: P) -> Result<*mut T, *mut T>;
    fn compare_exchange_weak<O, P>(&self, current: *mut T, new: *mut T, success: O, failure: P) -> Result<*mut T, *mut T>;
    fn into_inner(self) -> *mut T;
}

impl<K, V> HashMap<K, V> {
    fn new() -> HashMap<K, V>;
    fn with_capacity(capacity: usize) -> HashMap<K, V>;
    fn insert(&mut self, k: K, v: V) -> Option<V>;
    fn get<Q>(&self, k: &Q) -> Option<&V>;
    fn get_mut<Q>(&mut self, k: &Q) -> Option<&mut V>;
    fn contains_key<Q>(&self, k: &Q) -> bool;
    fn remove<Q>(&mut self, k: &Q) -> Option<V>;
    fn len(&self) -> usize;
    fn is_empty(&self) -> bool;
    fn clear(&mut self);
}

impl<K, V> BTreeMap<K, V> {
    fn new() -> BTreeMap<K, V>;
    fn insert(&mut self, key: K, value: V) -> Option<V>;
    fn get<Q>(&self, key: &Q) -> Option<&V>;
    fn get_mut<Q>(&mut self, key: &Q) -> Option<&mut V>;
    fn contains_key<Q>(&self, key: &Q) -> bool;
    fn remove<Q>(&mut self, key: &Q) -> Option<V>;
    fn len(&self) -> usize;
    fn is_empty(&self) -> bool;
    fn clear(&mut self);
}

impl<T> HashSet<T> {
    fn new() -> HashSet<T>;
    fn with_capacity(capacity: usize) -> HashSet<T>;
    fn insert(&mut self, value: T) -> bool;
    fn contains<Q>(&self, value: &Q) -> bool;
    fn remove<Q>(&mut self, value: &Q) -> bool;
    fn len(&self) -> usize;
    fn is_empty(&self) -> bool;
    fn clear(&mut self);
}

impl<T> BTreeSet<T> {
    fn new() -> BTreeSet<T>;
    fn insert(&mut self, value: T) -> bool;
    fn contains<Q>(&self, value: &Q) -> bool;
    fn remove<Q>(&mut self, value: &Q) -> bool;
    fn len(&self) -> usize;
    fn is_empty(&self) -> bool;
    fn clear(&mut self);
}

impl<T> VecDeque<T> {
    fn new() -> VecDeque<T>;
    fn with_capacity(capacity: usize) -> VecDeque<T>;
    fn push_back(&mut self, value: T);
    fn push_front(&mut self, value: T);
    fn pop_back(&mut self) -> Option<T>;
    fn pop_front(&mut self) -> Option<T>;
    fn front(&self) -> Option<&T>;
    fn back(&self) -> Option<&T>;
    fn front_mut(&mut self) -> Option<&mut T>;
    fn back_mut(&mut self) -> Option<&mut T>;
    fn contains(&self, x: &T) -> bool;
    fn len(&self) -> usize;
    fn is_empty(&self) -> bool;
    fn clear(&mut self);
}

impl<T> Mutex<T> {
    fn new(t: T) -> Mutex<T>;
    fn lock(&self) -> Result<MutexGuard<T>, PoisonError<MutexGuard<T>>>;
    fn into_inner(self) -> Result<T, PoisonError<T>>;
    fn get_mut(&mut self) -> Result<&mut T, PoisonError<&mut T>>;
}

impl<T> JoinHandle<T> {
    fn join(self) -> Result<T, Box<Any>>;
}

impl<T> Sender<T> {
    fn send(&self, t: T) -> Result<(), SendError<T>>;
}

impl<T> SyncSender<T> {
    fn send(&self, t: T) -> Result<(), SendError<T>>;
    fn try_send(&self, t: T) -> Result<(), TrySendError<T>>;
}

impl<T> Receiver<T> {
    fn recv(&self) -> Result<T, RecvError>;
    fn try_recv(&self) -> Result<T, TryRecvError>;
    fn recv_timeout(&self, timeout: Duration) -> Result<T, RecvTimeoutError>;
}

// Iterator producers.
impl<T> [T] {
    fn iter(&self) -> Iter<&T>;
    fn iter_mut(&mut self) -> Iter<&mut T>;
    fn windows(&self, size: usize) -> Iter<&[T]>;
    fn chunks(&self, chunk_size: usize) -> Iter<&[T]>;
}

impl<T> Option<T> {
    fn iter(&self) -> Iter<&T>;
}

impl str {
    fn chars(&self) -> Iter<char>;
    fn bytes(&self) -> Iter<u8>;
    fn char_indices(&self) -> Iter<(usize, char)>;
    fn lines(&self) -> Iter<&str>;
    fn split_whitespace(&self) -> Iter<&str>;
    fn split<P>(&self, pat: P) -> Iter<&str>;
    fn rsplit<P>(&self, pat: P) -> Iter<&str>;
    fn split_terminator<P>(&self, pat: P) -> Iter<&str>;
    fn split_inclusive<P>(&self, pat: P) -> Iter<&str>;
    fn splitn<P>(&self, n: usize, pat: P) -> Iter<&str>;
    fn rsplitn<P>(&self, n: usize, pat: P) -> Iter<&str>;
    fn matches<P>(&self, pat: P) -> Iter<&str>;
}

impl<K, V> HashMap<K, V> {
    fn iter(&self) -> Iter<(&K, &V)>;
    fn keys(&self) -> Iter<&K>;
    fn values(&self) -> Iter<&V>;
    fn values_mut(&mut self) -> Iter<&mut V>;
    fn into_keys(self) -> Iter<K>;
    fn into_values(self) -> Iter<V>;
}

impl<K, V> BTreeMap<K, V> {
    fn iter(&self) -> Iter<(&K, &V)>;
    fn keys(&self) -> Iter<&K>;
    fn values(&self) -> Iter<&V>;
    fn values_mut(&mut self) -> Iter<&mut V>;
}

impl<T> HashSet<T> {
    fn iter(&self) -> Iter<&T>;
}

impl<T> BTreeSet<T> {
    fn iter(&self) -> Iter<&T>;
}

impl<T> VecDeque<T> {
    fn iter(&self) -> Iter<&T>;
    fn iter_mut(&mut self) -> Iter<&mut T>;
}

impl<T> Receiver<T> {
    fn iter(&self) -> Iter<T>;
    fn try_iter(&self) -> Iter<T>;
}

// Iterator methods (sum and product are typed by the inferer itself).
impl<T> Iter<T> {
    fn next(&mut self) -> Option<T>;
    fn map<B, F: FnMut(T) -> B>(self, f: F) -> Iter<B>;
    fn filter<P: FnMut(&T) -> bool>(self, predicate: P) -> Iter<T>;
    fn filter_map<B, F: FnMut(T) -> Option<B>>(self, f: F) -> Iter<B>;
    fn enumerate(self) -> Iter<(usize, T)>;
    fn rev(self) -> Iter<T>;
    fn fuse(self) -> Iter<T>;
    fn skip(self, n: usize) -> Iter<T>;
    fn take(self, n: usize) -> Iter<T>;
    fn step_by(self, step: usize) -> Iter<T>;
    fn skip_while<P: FnMut(&T) -> bool>(self, predicate: P) -> Iter<T>;
    fn take_while<P: FnMut(&T) -> bool>(self, predicate: P) -> Iter<T>;
    fn count(self) -> usize;
    fn last(self) -> Option<T>;
    fn nth(&mut self, n: usize) -> Option<T>;
    fn any<F: FnMut(T) -> bool>(&mut self, f: F) -> bool;
    fn all<F: FnMut(T) -> bool>(&mut self, f: F) -> bool;
    fn find<P: FnMut(&T) -> bool>(&mut self, predicate: P) -> Option<T>;
    fn find_map<B, F: FnMut(T) -> Option<B>>(&mut self, f: F) -> Option<B>;
    fn position<P: FnMut(T) -> bool>(&mut self, predicate: P) -> Option<usize>;
    fn for_each<F: FnMut(T)>(self, f: F);
    fn fold<B, F: FnMut(B, T) -> B>(self, init: B, f: F) -> B;
    fn max(self) -> Option<T>;
    fn min(self) -> Option<T>;
    fn max_by_key<B, F: FnMut(&T) -> B>(self, f: F) -> Option<T>;
    fn min_by_key<B, F: FnMut(&T) -> B>(self, f: F) -> Option<T>;
    fn into_iter(self) -> Iter<T>;
}

impl<T> Iter<&T> {
    fn cloned(self) -> Iter<T>;
    fn copied(self) -> Iter<T>;
}

// Inherent methods of every integer type: `Int` stands for the receiver's
// own integer type (std_sigs.go keys every concrete integer as `Int`).
// Methods only signed or only unsigned types have are listed when their
// signature is the same shape; the E0599 checks judge their existence.
impl<Int> Int {
    fn pow(self, exp: u32) -> Int;
    fn checked_add(self, rhs: Int) -> Option<Int>;
    fn checked_sub(self, rhs: Int) -> Option<Int>;
    fn checked_mul(self, rhs: Int) -> Option<Int>;
    fn checked_div(self, rhs: Int) -> Option<Int>;
    fn checked_rem(self, rhs: Int) -> Option<Int>;
    fn checked_div_euclid(self, rhs: Int) -> Option<Int>;
    fn checked_rem_euclid(self, rhs: Int) -> Option<Int>;
    fn checked_neg(self) -> Option<Int>;
    fn checked_abs(self) -> Option<Int>;
    fn checked_shl(self, rhs: u32) -> Option<Int>;
    fn checked_shr(self, rhs: u32) -> Option<Int>;
    fn checked_pow(self, exp: u32) -> Option<Int>;
    fn checked_next_power_of_two(self) -> Option<Int>;
    fn saturating_add(self, rhs: Int) -> Int;
    fn saturating_sub(self, rhs: Int) -> Int;
    fn saturating_mul(self, rhs: Int) -> Int;
    fn saturating_div(self, rhs: Int) -> Int;
    fn saturating_pow(self, exp: u32) -> Int;
    fn wrapping_add(self, rhs: Int) -> Int;
    fn wrapping_sub(self, rhs: Int) -> Int;
    fn wrapping_mul(self, rhs: Int) -> Int;
    fn wrapping_div(self, rhs: Int) -> Int;
    fn wrapping_rem(self, rhs: Int) -> Int;
    fn wrapping_neg(self) -> Int;
    fn wrapping_abs(self) -> Int;
    fn wrapping_shl(self, rhs: u32) -> Int;
    fn wrapping_shr(self, rhs: u32) -> Int;
    fn wrapping_pow(self, exp: u32) -> Int;
    fn overflowing_add(self, rhs: Int) -> (Int, bool);
    fn overflowing_sub(self, rhs: Int) -> (Int, bool);
    fn overflowing_mul(self, rhs: Int) -> (Int, bool);
    fn count_ones(self) -> u32;
    fn count_zeros(self) -> u32;
    fn leading_zeros(self) -> u32;
    fn trailing_zeros(self) -> u32;
    fn leading_ones(self) -> u32;
    fn trailing_ones(self) -> u32;
    fn rotate_left(self, n: u32) -> Int;
    fn rotate_right(self, n: u32) -> Int;
    fn swap_bytes(self) -> Int;
    fn reverse_bits(self) -> Int;
    fn to_be(self) -> Int;
    fn to_le(self) -> Int;
    fn div_euclid(self, rhs: Int) -> Int;
    fn rem_euclid(self, rhs: Int) -> Int;
    fn abs(self) -> Int;
    fn signum(self) -> Int;
    fn is_positive(self) -> bool;
    fn is_negative(self) -> bool;
    fn is_power_of_two(self) -> bool;
    fn next_power_of_two(self) -> Int;
    fn ilog2(self) -> u32;
    fn ilog10(self) -> u32;
    fn isqrt(self) -> Int;
}

// Inherent methods of f32 and f64 (`Float` is the receiver's type).
impl<Float> Float {
    fn sqrt(self) -> Float;
    fn cbrt(self) -> Float;
    fn abs(self) -> Float;
    fn floor(self) -> Float;
    fn ceil(self) -> Float;
    fn round(self) -> Float;
    fn trunc(self) -> Float;
    fn fract(self) -> Float;
    fn exp(self) -> Float;
    fn exp2(self) -> Float;
    fn ln(self) -> Float;
    fn log2(self) -> Float;
    fn log10(self) -> Float;
    fn log(self, base: Float) -> Float;
    fn sin(self) -> Float;
    fn cos(self) -> Float;
    fn tan(self) -> Float;
    fn asin(self) -> Float;
    fn acos(self) -> Float;
    fn atan(self) -> Float;
    fn atan2(self, other: Float) -> Float;
    fn sinh(self) -> Float;
    fn cosh(self) -> Float;
    fn tanh(self) -> Float;
    fn sin_cos(self) -> (Float, Float);
    fn hypot(self, other: Float) -> Float;
    fn recip(self) -> Float;
    fn to_degrees(self) -> Float;
    fn to_radians(self) -> Float;
    fn signum(self) -> Float;
    fn copysign(self, sign: Float) -> Float;
    fn powi(self, n: i32) -> Float;
    fn powf(self, n: Float) -> Float;
    fn mul_add(self, a: Float, b: Float) -> Float;
    fn min(self, other: Float) -> Float;
    fn max(self, other: Float) -> Float;
    fn clamp(self, min: Float, max: Float) -> Float;
    fn div_euclid(self, rhs: Float) -> Float;
    fn rem_euclid(self, rhs: Float) -> Float;
    fn is_nan(self) -> bool;
    fn is_infinite(self) -> bool;
    fn is_finite(self) -> bool;
    fn is_normal(self) -> bool;
    fn is_sign_positive(self) -> bool;
    fn is_sign_negative(self) -> bool;
}
