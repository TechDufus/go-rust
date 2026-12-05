// Signatures of std methods for the static checker's type inference
// (interp/std_sigs.go). Only inherent methods are listed, exactly as std
// declares them (lifetimes and bounds the checker does not use left out):
// a wrong entry rejects valid programs. Types the checker does not model
// (iterators, projections) are not listed; their methods stay unjudged.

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
    fn split_at(&self, mid: usize) -> (&[T], &[T]);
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
}

impl<T> Rc<T> {
    fn new(value: T) -> Rc<T>;
}

impl<T> Arc<T> {
    fn new(data: T) -> Arc<T>;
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
