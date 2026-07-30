# Architecture 

## Database models
### 3 Tables 

#### Accounts
- Keeps track of the user id and currency 
1. Account id
2. Currenncy

#### Transfers 
- Tracks the transfers themseleves 
1. Transfer id
2. Status of transfer
3. Amount involved in this transfer
4. Idempotency key 
5. Currency
6. Created at
7. Response body in the case of a retry 

#### Entries
- Track the individual movements of the transfers
1. Account id taken as a FK 
2. Transfer id taken as a FK
3. Entry id
4. Amount being transferred in / out of this account
5. Currency
