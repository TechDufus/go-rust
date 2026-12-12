// `self.base.consume(item)` where `base: F` and the impl bounds `F: Folder<T>`
// (rayon's ClonedFolder / FilterFolder): a field receiver typed by a struct
// parameter takes the impl's bounds on that parameter.
trait Consumer<Item> {
    type Folder: Folder<Item>;
    fn into_folder(self) -> Self::Folder;
}

trait Folder<Item> {
    fn consume(self, item: Item) -> Self;
    fn done(self) -> Vec<String>;
}

struct ListVec;
struct ListVecFolder<T> {
    v: Vec<T>,
}

impl<T: std::fmt::Debug> Consumer<T> for ListVec {
    type Folder = ListVecFolder<T>;
    fn into_folder(self) -> ListVecFolder<T> {
        ListVecFolder { v: Vec::new() }
    }
}

impl<T: std::fmt::Debug> Folder<T> for ListVecFolder<T> {
    fn consume(mut self, item: T) -> Self {
        self.v.push(item);
        self
    }
    fn done(self) -> Vec<String> {
        self.v.iter().map(|x| format!("{:?}", x)).collect()
    }
}

struct Cloned<C> {
    base: C,
}
struct ClonedFolder<F> {
    base: F,
}

impl<'a, T, C> Consumer<&'a T> for Cloned<C>
where
    C: Consumer<T>,
    T: 'a + Clone,
{
    type Folder = ClonedFolder<C::Folder>;
    fn into_folder(self) -> Self::Folder {
        ClonedFolder { base: self.base.into_folder() }
    }
}

impl<'a, T, F> Folder<&'a T> for ClonedFolder<F>
where
    F: Folder<T>,
    T: 'a + Clone,
{
    fn consume(self, item: &'a T) -> Self {
        ClonedFolder { base: self.base.consume(item.clone()) }
    }
    fn done(self) -> Vec<String> {
        self.base.done()
    }
}

struct FilterC<C, P> {
    base: C,
    p: P,
}
struct FilterF<F, P> {
    base: F,
    p: P,
}

impl<T, C, P> Consumer<T> for FilterC<C, P>
where
    C: Consumer<T>,
    P: Fn(&T) -> bool,
{
    type Folder = FilterF<C::Folder, P>;
    fn into_folder(self) -> Self::Folder {
        FilterF { base: self.base.into_folder(), p: self.p }
    }
}

impl<T, F, P> Folder<T> for FilterF<F, P>
where
    F: Folder<T>,
    P: Fn(&T) -> bool,
{
    fn consume(self, item: T) -> Self {
        if (self.p)(&item) {
            FilterF { base: self.base.consume(item), p: self.p }
        } else {
            self
        }
    }
    fn done(self) -> Vec<String> {
        self.base.done()
    }
}

fn drive<'a, C: Consumer<&'a u64>>(items: &'a [u64], c: C) -> Vec<String> {
    let mut f = c.into_folder();
    for i in items {
        f = f.consume(i);
    }
    f.done()
}

fn main() {
    let v = vec![1u64, 2, 3];
    println!("{:?}", drive(&v, Cloned { base: ListVec }));
    println!("{:?}", drive(&v, FilterC { base: Cloned { base: ListVec }, p: |x: &&u64| **x != 2 }));
}
