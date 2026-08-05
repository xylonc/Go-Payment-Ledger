CREATE TABLE accounts(
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    currency CHAR(3) NOT NULL CHECK (currency IN ('SGD', 'USD', 'MYR'))
);

CREATE TABLE transfers(
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    idempotency_key TEXT NOT NULL UNIQUE ,
    amount BIGINT NOT NULL CHECK(amount > 0),
    status TEXT NOT NULL CHECK(status IN('succeeded', 'failed')),
    currency CHAR(3) NOT NULL CHECK (currency IN ('SGD', 'USD', 'MYR')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    response_body TEXT NOT NULL
);

CREATE TABLE entries(
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    transfer_id BIGINT NOT NULL REFERENCES transfers(id),
    account_id BIGINT NOT NULL REFERENCES accounts(id),
    amount BIGINT NOT NULL CHECK(amount <> 0),
    currency CHAR(3) NOT NULL CHECK (currency IN ('SGD', 'USD', 'MYR'))
);