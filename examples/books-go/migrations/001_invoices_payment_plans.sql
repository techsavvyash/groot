CREATE TABLE invoices_payment_plans (
    payments integer PRIMARY KEY CHECK (payments BETWEEN 1 AND 120)
);

INSERT INTO invoices_payment_plans (payments) VALUES (1), (3);
