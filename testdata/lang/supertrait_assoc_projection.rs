// `C::Result` where `C: Unindexed<Item>` and `Result` is declared on the
// supertrait `Consumer<Item>` (rayon's UnindexedConsumer): the projection
// follows the supertrait with its arguments substituted.
trait Consumer<Item> {
    type Result;
    fn consume_all(self, items: Vec<Item>) -> Self::Result;
}

trait Unindexed<Item>: Consumer<Item> {}

struct ListVec;

impl<T> Consumer<T> for ListVec {
    type Result = Vec<Vec<T>>;
    fn consume_all(self, items: Vec<T>) -> Vec<Vec<T>> {
        vec![items]
    }
}

impl<T> Unindexed<T> for ListVec {}

trait Par {
    type Item;
    fn items(self) -> Vec<Self::Item>;
    fn drive<C>(self, c: C) -> C::Result
    where
        C: Unindexed<Self::Item>,
        Self: Sized,
    {
        c.consume_all(self.items())
    }
}

struct Strs(Vec<String>);

impl Par for Strs {
    type Item = String;
    fn items(self) -> Vec<String> {
        self.0
    }
}

fn main() {
    let r = Strs(vec!["a".to_string(), "b".to_string()]).drive(ListVec);
    println!("{:?}", r);
}
