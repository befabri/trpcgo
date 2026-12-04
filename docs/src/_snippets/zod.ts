import { z } from "zod";

// Helper defined earlier in the generated file.
declare function $trpcgoEmail(): z.core.$ZodCheck<string>;

export const RoleSchema = z.string().meta({ id: "Role" });

export const CreateUserInputSchema = z.strictObject({
  name: z.string().min(1).max(100),
  email: z.string().check($trpcgoEmail()),
  role: z.enum(["admin", "editor"]),
}).meta({ id: "CreateUserInput" });
