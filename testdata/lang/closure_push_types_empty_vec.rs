// An empty `Vec::new()` filled only inside closures: one passed as `&mut F`
// whose `F: FnMut(&Table, &Vec<String>, bool)` bound types its params
// (toml_edit DocumentMut Display), and one with annotated params.
#[derive(Debug)]
struct Table {
    pos: Option<usize>,
    name: &'static str,
    kids: Vec<Table>,
}

impl Table {
    fn position(&self) -> Option<usize> {
        self.pos
    }
}

fn visit<'t, F>(t: &'t Table, path: &mut Vec<String>, arr: bool, cb: &mut F) -> Result<(), ()>
where
    F: FnMut(&'t Table, &Vec<String>, bool) -> Result<(), ()>,
{
    cb(t, path, arr)?;
    for k in &t.kids {
        path.push(k.name.to_string());
        visit(k, path, !arr, cb)?;
        path.pop();
    }
    Ok(())
}

fn main_tables() {
    let root = Table {
        pos: None,
        name: "root",
        kids: vec![
            Table { pos: Some(7), name: "b", kids: vec![] },
            Table { pos: Some(2), name: "a", kids: vec![Table { pos: None, name: "c", kids: vec![] }] },
        ],
    };
    let mut path = Vec::new();
    let mut last_position = 0;
    let mut tables = Vec::new();
    visit(&root, &mut path, false, &mut |t, p, is_array| {
        if let Some(pos) = t.position() {
            last_position = pos;
        }
        tables.push((last_position, t, p.clone(), is_array));
        Ok(())
    })
    .unwrap();
    tables.sort_by_key(|&(id, _, _, _)| id);
    for (id, table, path, arr) in tables {
        println!("{} {} {:?} {}", id, table.name, path, arr);
    }
}
fn main_keep() {
    let mut src = vec![String::from("a")];
    let mut keep = Vec::new();
    {
        let mut f = |p: &Vec<String>| keep.push(p.clone());
        f(&src);
    }
    src.push("b".into());
    let r = &src;
    let c = r.clone();
    src.pop();
    src.pop();
    println!("{:?} {:?}", keep, c);
    let mut g = Vec::new();
    let mut h = |p: &Vec<String>| g.push(p.clone());
    let mut path = vec![String::from("x")];
    h(&path);
    path.pop();
    println!("{:?}", g);
}
fn main() {
    main_tables();
    main_keep();
}
