// `let fields = it.map(..?..).collect::<Result<Vec<_>, E>>()?;` later passed
// as `&fields` to a `&[T]` parameter: the binding is a Vec (no FromIterator
// for slices), not the slice the use shows (clap_derive's parser).
#[derive(Debug)]
struct Error(String);

struct Field {
    name: &'static str,
}

struct Punct {
    v: Vec<Field>,
}
struct Iter<'a> {
    v: &'a [Field],
    i: usize,
}
impl<'a> Iterator for Iter<'a> {
    type Item = &'a Field;
    fn next(&mut self) -> Option<&'a Field> {
        let r = self.v.get(self.i);
        self.i += 1;
        r
    }
}
impl Punct {
    fn new() -> Punct {
        Punct { v: Vec::new() }
    }
    fn iter(&self) -> Iter<'_> {
        Iter { v: &self.v, i: 0 }
    }
}

#[derive(Debug)]
struct Item(usize);

impl Item {
    fn from_struct(k: usize) -> Result<Item, Error> {
        Ok(Item(k))
    }
    fn casing(&self) -> usize {
        self.0
    }
    fn from_field(f: &Field, k: usize) -> Result<Item, Error> {
        if f.name.is_empty() {
            return Err(Error(format!("empty at {}", k)));
        }
        Ok(Item(f.name.len() + k))
    }
}

fn gen(item: &Item, fields: &[(&Field, Item)]) -> String {
    format!("{:?} {}", item, fields.iter().map(|(f, i)| format!("{}={:?}", f.name, i)).collect::<Vec<_>>().join(","))
}

fn derive(k: usize, extra: bool) -> Result<String, Error> {
    let item = Item::from_struct(k)?;
    let mut fields = Punct::new();
    fields.v.push(Field { name: "ab" });
    if extra {
        fields.v.push(Field { name: "" });
    }
    let fields = fields
        .iter()
        .map(|field| {
            let item = Item::from_field(field, item.casing())?;
            Ok((field, item))
        })
        .collect::<Result<Vec<_>, Error>>()?;
    Ok(gen(&item, &fields))
}

fn main() {
    println!("{:?}", derive(1, false));
    println!("{:?}", derive(2, true));
}
