import { createServer } from "node:http";

class UnknownSku extends Error {
  constructor(public sku: string) {
    super(`unknown ${sku}`);
  }
}

class OutOfStock extends Error {
  constructor(public sku: string, public left: number) {
    super(`only ${left} ${sku} left`);
  }
}

const Pricing = {
  async price(sku: string): Promise<number> {
    switch (sku) {
      case "pen": return 3;
      case "pad": return 7;
      case "ink": return 12;
    }
    throw new UnknownSku(sku);
  },
  async check(sku: string, qty: number): Promise<void> {
    const stock: Record<string, number> = { pen: 10, pad: 2, ink: 5 };
    const have = stock[sku];
    if (have === undefined) throw new UnknownSku(sku);
    if (qty > have) throw new OutOfStock(sku, have);
  },
};

const Orders = {
  async total(skus: string[], qtys: number[]): Promise<number> {
    const amounts = await Promise.all(
      skus.map(async (sku, i) => {
        await Pricing.check(sku, qtys[i]);
        return (await Pricing.price(sku)) * qtys[i];
      }),
    );
    return amounts.reduce((a, b) => a + b, 0);
  },
};

async function solve(): Promise<string> {
  const skus = [["pen", "pad"], ["pad"], ["ink", "glue"], ["pen", "ink"]];
  const qtys = [[4, 1], [3], [1, 1], [10, 5]];
  const out: string[] = [];
  for (let i = 0; i < skus.length; i++) {
    try {
      out.push(`order ${i}: total ${await Orders.total(skus[i], qtys[i])}`);
    } catch (e) {
      if (e instanceof OutOfStock) out.push(`order ${i}: only ${e.left} ${e.sku} left`);
      else if (e instanceof UnknownSku) out.push(`order ${i}: unknown ${e.sku}`);
      else throw e;
    }
  }
  return out.join("\n");
}

let total = 0;
let last = "";
for (let i = 0; i < 100000; i++) {
  last = await solve();
  total += Buffer.byteLength(last);
}
console.log(last);
console.log(`checksum ${total}`);

createServer((req, res) => {
  if (req.method !== "POST" || req.url !== "/solution/Orders/total") {
    res.writeHead(404).end();
    return;
  }
  let body = "";
  req.on("data", (chunk) => (body += chunk));
  req.on("end", async () => {
    try {
      const { skus, qtys } = JSON.parse(body);
      const t = await Orders.total(skus, qtys);
      res.writeHead(200, { "Content-Type": "application/json" }).end(JSON.stringify(t));
    } catch (e) {
      const status = e instanceof UnknownSku || e instanceof OutOfStock ? 422 : 400;
      res.writeHead(status).end(String(e instanceof Error ? e.message : e));
    }
  });
}).listen(Number(process.env.ORDERS_PORT || "7824"), "127.0.0.1");
